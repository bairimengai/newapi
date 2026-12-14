package linemanager

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"net/http"
	"time"
)

type mixGroupTraffic struct {
	ID       string `json:"id"`
	Inflight int    `json:"inflight"`
	Queued   int    `json:"queued"`
}
type mixModelTraffic struct {
	ChannelID      int    `json:"channel_id"`
	Model          string `json:"model"`
	Inflight       int    `json:"inflight"`
	EffectiveLimit int    `json:"effective_limit"`
}
type mixTraffic struct {
	Groups []mixGroupTraffic `json:"groups"`
	Models []mixModelTraffic `json:"models"`
}

func (m *Manager) mixTraffic(ctx context.Context, line, alias string) (mixTraffic, error) {
	result := mixTraffic{Groups: []mixGroupTraffic{}, Models: []mixModelTraffic{}}
	m.mu.RLock()
	indices := map[admissionModel]int{}
	for _, l := range m.snapshot.Config.Routing.Lines {
		if l.ID != line {
			continue
		}
		for _, p := range l.Pools {
			if p.Alias != alias {
				continue
			}
			for _, ch := range p.Channels {
				for _, model := range ch.Models {
					k := admissionModel{ch.ID, model.Name}
					limit := m.modelLimits[k]
					if cap := m.snapshot.Config.Execution.MaxInflightPerChannel; cap > 0 && (limit == 0 || cap < limit) {
						limit = cap
					}
					indices[k] = len(result.Models)
					result.Models = append(result.Models, mixModelTraffic{ChannelID: k.channel, Model: k.model, EffectiveLimit: limit})
				}
			}
		}
	}
	m.mu.RUnlock()
	if !m.clustered() {
		x := &m.execution
		x.mu.Lock()
		defer x.mu.Unlock()
		for k, g := range x.groups {
			if k.line == line && k.alias == alias {
				result.Groups = append(result.Groups, mixGroupTraffic{k.id, g.active, len(g.waiting)})
			}
		}
		for k, i := range indices {
			result.Models[i].Inflight = x.models[k]
		}
		return result, nil
	}
	db := m.db.WithContext(ctx)
	now, err := databaseMillis(db)
	if err != nil {
		return result, err
	}
	base := db.Model(&ClusterAdmission{}).Where("cluster = ? AND expires_at > ?", m.cluster.namespace, now)
	if err := base.Session(&gorm.Session{}).Where("mix_line = ? AND mix_alias = ? AND mix_group <> ''", line, alias).Select("mix_group AS id,SUM(CASE WHEN state='active' THEN 1 ELSE 0 END) AS inflight,SUM(CASE WHEN state='queued' THEN 1 ELSE 0 END) AS queued").Group("mix_group").Scan(&result.Groups).Error; err != nil {
		return result, err
	}
	var counts []mixModelTraffic
	err = base.Where("state = ? AND model <> ''", "active").Select("channel_id, model, COUNT(*) AS inflight").Group("channel_id,model").Scan(&counts).Error
	for _, row := range counts {
		if i, ok := indices[admissionModel{row.ChannelID, row.Model}]; ok {
			result.Models[i].Inflight = row.Inflight
		}
	}
	return result, err
}
func mixTrafficHTTP(c *gin.Context) {
	line, alias := c.Query("line_id"), c.Query("alias")
	if line == "" || alias == "" {
		fail(c, errors.New("line and alias required"))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	data, err := Default.mixTraffic(ctx, line, alias)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Traffic data is temporarily unavailable"})
		return
	}
	ok(c, data)
}
