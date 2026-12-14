package linemanager

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
)

type channelTraffic struct {
	ChannelID int   `json:"channel_id"`
	Inflight  int64 `json:"inflight"`
	Queued    int64 `json:"queued"`
}

type trafficSnapshot struct {
	Inflight                int64            `json:"inflight"`
	Queued                  int64            `json:"queued"`
	RequestsLastMinute      int64            `json:"requests_last_minute"`
	Channels                []channelTraffic `json:"channels"`
	RedistributionSupported bool             `json:"redistribution_supported"`
}

// traffic counts enhanced logical requests once, including those still running.
// Inflight and queued count admission slots at the gateway, across all gateways
// in cluster mode. A provider's own queue is outside this measurement.
func (m *Manager) traffic(ctx context.Context) (trafficSnapshot, error) {
	result := trafficSnapshot{Channels: []channelTraffic{}, RedistributionSupported: !m.clustered()}
	db := m.db.WithContext(ctx)
	now := time.Now().Unix()
	if m.clustered() {
		millis, err := databaseMillis(db)
		if err != nil {
			return trafficSnapshot{}, err
		}
		now = millis / 1000
		err = db.Model(&ClusterAdmission{}).
			Select("channel_id, SUM(CASE WHEN state = ? THEN 1 ELSE 0 END) AS inflight, SUM(CASE WHEN state = ? THEN 1 ELSE 0 END) AS queued", "active", "queued").
			Where("cluster = ? AND expires_at > ? AND state IN ?", m.cluster.namespace, millis, []string{"active", "queued"}).
			Group("channel_id").Order("channel_id").Find(&result.Channels).Error
		if err != nil {
			return trafficSnapshot{}, err
		}
	} else {
		x := &m.execution
		x.mu.Lock()
		for id, slots := range x.channels {
			if slots.active > 0 || slots.queued > 0 {
				result.Channels = append(result.Channels, channelTraffic{ChannelID: id, Inflight: int64(slots.active), Queued: int64(slots.queued)})
			}
		}
		for _, g := range x.groups {
			result.Queued += int64(len(g.waiting))
		}
		x.mu.Unlock()
		slices.SortFunc(result.Channels, func(a, b channelTraffic) int { return cmp.Compare(a.ChannelID, b.ChannelID) })
	}
	for _, ch := range result.Channels {
		result.Inflight += ch.Inflight
		result.Queued += ch.Queued
	}
	result.Channels = slices.DeleteFunc(result.Channels, func(ch channelTraffic) bool { return ch.ChannelID == 0 })
	if err := db.Model(&Trace{}).Where("created_at > ? AND created_at <= ?", now-60, now).Count(&result.RequestsLastMinute).Error; err != nil {
		return trafficSnapshot{}, err
	}
	return result, nil
}

func trafficHTTP(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	status, err := Default.traffic(ctx)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Traffic data is temporarily unavailable"})
		return
	}
	ok(c, status)
}
