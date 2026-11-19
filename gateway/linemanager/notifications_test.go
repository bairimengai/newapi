package linemanager

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"local/newapi/healthkit"
)

func enableTestNotifications(t *testing.T, m *Manager) {
	t.Helper()
	snapshot := m.Snapshot()
	snapshot.Config.Notifications.Enabled = true
	snapshot.Config.Notifications.Recipients = []string{"ops@example.invalid"}
	_, err := m.Publish(snapshot.Revision, snapshot.Config, 1, "local notification fixture")
	require.NoError(t, err)
}

func addTestIncident(t *testing.T, m *Manager, at time.Time, kind, entity string, epoch uint64, version int64) Incident {
	t.Helper()
	payload, err := common.Marshal(map[string]any{"entity_key": entity, "epoch": epoch, "rule_version": version, "previous": Attempt{ChannelID: 1, Model: "m", Status: 503, Quality: "failure"}, "current": Attempt{ChannelID: 2, Model: "m", Success: true, Quality: "success"}})
	require.NoError(t, err)
	event := Incident{CreatedAt: at.Unix(), Kind: kind, Key: entity, RequestID: "fixture", Detail: LargeText(payload), NextAttempt: at.Unix()}
	require.NoError(t, prepareIncident(&event, m.Snapshot().Config.Notifications))
	require.NoError(t, m.db.Create(&event).Error)
	return event
}

func TestNotificationsMergeWithoutRemovingEvidenceAndEscalate(t *testing.T) {
	m := testHealthManager(t)
	enableTestNotifications(t, m)
	now := time.Unix(1900000000, 0)
	for range 6 {
		addTestIncident(t, m, now, "request_switch", "model:1:ExactModel", 4, 2)
	}
	require.NoError(t, m.queueNotifications(now))
	var notifications []Notification
	require.NoError(t, m.db.Order("id ASC").Find(&notifications).Error)
	require.Len(t, notifications, 2)
	assert.EqualValues(t, 1, notifications[0].EventCount)
	assert.EqualValues(t, 5, notifications[1].EventCount)
	assert.Equal(t, now.Unix(), notifications[0].DueAt)
	assert.Equal(t, now.Add(5*time.Minute).Unix(), notifications[1].DueAt)
	assert.Equal(t, notifications[0].CaseID, notifications[1].CaseID)
	for _, fixture := range []struct {
		kind, key string
		epoch     uint64
		version   int64
	}{
		{"no_backup", "model:1:ExactModel", 4, 2},
		{"request_switch", "model:1:exactmodel", 4, 2},
		{"request_switch", "model:1:ExactModel", 4, 3},
		{"request_switch", "model:1:ExactModel", 8, 2},
	} {
		addTestIncident(t, m, now, fixture.kind, fixture.key, fixture.epoch, fixture.version)
	}
	require.NoError(t, m.queueNotifications(now))
	require.NoError(t, m.queueNotifications(now), "repeated ingest cannot duplicate messages")
	var events, links int64
	require.NoError(t, m.db.Model(&Incident{}).Count(&events).Error)
	require.NoError(t, m.db.Model(&NotificationCaseEvent{}).Count(&links).Error)
	assert.EqualValues(t, 10, events)
	assert.Equal(t, events, links)
	require.NoError(t, m.db.Order("id ASC").Find(&notifications).Error)
	require.Len(t, notifications, 6)
	assert.Equal(t, notifications[0].CaseID, notifications[2].CaseID, "explicit no-backup event stays in its incident")
	assert.Equal(t, now.Unix(), notifications[2].DueAt, "escalation does not wait for the summary window")
	for _, n := range notifications[3:] {
		assert.NotEqual(t, notifications[0].CaseID, n.CaseID, "different case-sensitive scope, rule or epoch cannot merge")
	}
	status, err := m.NotificationStatus(now.Add(time.Minute))
	require.NoError(t, err)
	assert.EqualValues(t, 6, status.Pending)
	assert.EqualValues(t, 60, status.OldestPendingSeconds)
	assert.Zero(t, status.UnbatchedEvents)
}

func TestNotificationRecordsLineOnlyFallback(t *testing.T) {
	m := testHealthManager(t)
	previous := Attempt{ChannelID: 1, Model: "m", LineID: "primary", Quality: "failure"}
	current := Attempt{ChannelID: 1, Model: "m", LineID: "backup", Quality: "success", Success: true}
	m.RecordSwitchWithContext("line-switch", previous, current, "route_candidate:test", 1, 1)
	var events []Incident
	require.NoError(t, m.db.Find(&events).Error)
	require.Len(t, events, 1)
	_, body := incidentMail(events[0])
	assert.Contains(t, body, "线路 primary")
	assert.Contains(t, body, "线路 backup")
	current.LineID = previous.LineID
	m.RecordSwitchWithContext("same-candidate", previous, current, "route_candidate:test", 1, 1)
	var count int64
	require.NoError(t, m.db.Model(&Incident{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestNotificationEpochTransitionsAndHistoricalInvalidData(t *testing.T) {
	m := testHealthManager(t)
	now := time.Unix(1900000000, 0)
	addTestIncident(t, m, now, "request_switch", "model:1:m", 1, 2)
	for _, event := range []healthkit.Event{
		{Key: "model:1:m", Kind: "automatic_penalty", Epoch: 2, Before: healthkit.Available, After: healthkit.Disabled, Rule: healthkit.Rule{Version: 2}},
		{Key: "model:1:m", Kind: "recovered", Epoch: 3, Before: healthkit.Disabled, After: healthkit.Available, Rule: healthkit.Rule{Version: 2}},
	} {
		payload, err := common.Marshal(event)
		require.NoError(t, err)
		require.NoError(t, m.db.Create(&Incident{CreatedAt: now.Unix(), Kind: event.Kind, Key: event.Key, Detail: LargeText(payload), Delivery: "disabled"}).Error)
	}
	addTestIncident(t, m, now, "request_switch", "model:1:m", 3, 2)
	require.NoError(t, m.db.Create(&Incident{CreatedAt: now.Unix(), Kind: "legacy", Key: "broken", Detail: "malformed", Delivery: "pending", Recipients: "broken"}).Error)
	require.NoError(t, m.queueNotifications(now))
	var cases []NotificationCase
	require.NoError(t, m.db.Order("last_event_id ASC").Find(&cases).Error)
	require.Len(t, cases, 3)
	assert.EqualValues(t, 3, cases[0].EventCount)
	assert.Equal(t, "resolved", cases[0].Status)
	assert.EqualValues(t, 1, cases[1].EventCount)
	var bad Incident
	require.NoError(t, m.db.Where("kind = ?", "legacy").First(&bad).Error)
	assert.Equal(t, "failed", bad.Delivery)
}

func TestNotificationDeliveryRetriesResendsAndRevokedRecipients(t *testing.T) {
	m := testHealthManager(t)
	enableTestNotifications(t, m)
	now := time.Unix(1900000000, 0)
	addTestIncident(t, m, now, "request_switch", "model:1:m", 1, 2)
	require.NoError(t, m.queueNotifications(now))
	sends := 0
	send := func(subject, to, body string) error {
		sends++
		assert.Equal(t, "ops@example.invalid", to)
		assert.Contains(t, body, "SMTP 接受不等于已读")
		if sends == 1 {
			return errors.New("SMTP failed Bearer supersecret sk-123456789")
		}
		return nil
	}
	require.NoError(t, m.deliverNotification(now, send))
	require.NoError(t, m.deliverNotification(now.Add(29*time.Second), send))
	assert.Equal(t, 1, sends)
	require.NoError(t, m.deliverNotification(now.Add(30*time.Second), send))
	var item Notification
	require.NoError(t, m.db.First(&item).Error)
	assert.Equal(t, "smtp_accepted", item.Status)
	assert.Equal(t, 2, item.Tries)
	var attempts []NotificationDelivery
	require.NoError(t, m.db.Order("id ASC").Find(&attempts).Error)
	require.Len(t, attempts, 2)
	assert.Equal(t, "failed", attempts[0].Status)
	assert.NotContains(t, attempts[0].Error, "supersecret")
	assert.NotContains(t, attempts[0].Error, "sk-123456789")
	assert.Equal(t, "smtp_accepted", attempts[1].Status)
	resend, err := m.ResendNotification(item.ID, 7, "admin-click-1", "repeat")
	require.NoError(t, err)
	repeated, err := m.ResendNotification(item.ID, 7, "admin-click-1", "repeat")
	require.NoError(t, err)
	assert.Equal(t, resend.ID, repeated.ID)
	assert.Equal(t, item.ID, resend.ResendOf)
	assert.Equal(t, 7, resend.ActorID)
	_, err = m.ResendNotification(resend.ID, 7, "admin-click-2", "")
	require.Error(t, err, "a queued notification cannot be replayed again")
	snapshot := m.Snapshot()
	snapshot.Config.Notifications.Recipients = []string{"replacement@example.invalid"}
	_, err = m.Publish(snapshot.Revision, snapshot.Config, 7, "revoke recipient")
	require.NoError(t, err)
	require.NoError(t, m.deliverNotification(now.Add(time.Minute), send))
	assert.Equal(t, 2, sends, "new recipients never receive old snapshots and revoked recipients stop")
	require.NoError(t, m.db.First(&resend, resend.ID).Error)
	assert.Equal(t, "cancelled", resend.Status)
	var states int64
	require.NoError(t, m.db.Model(&StateRecord{}).Count(&states).Error)
	assert.Zero(t, states, "resend does not change channel health")
}

func TestNotificationSubscriptionRateAndUnknownAcknowledgement(t *testing.T) {
	m := testHealthManager(t)
	snapshot := m.Snapshot()
	snapshot.Config.Notifications = NotificationsConfig{Enabled: true, MaxRetries: 3, MaxPerMinute: 1, Groups: []NotificationGroup{{ID: "escalation", Enabled: true, Recipients: []string{"ops@example.invalid"}, Events: []string{"no_backup"}}}}
	_, err := m.Publish(snapshot.Revision, snapshot.Config, 1, "subscription")
	require.NoError(t, err)
	now := time.Unix(1900000000, 0)
	ignored := addTestIncident(t, m, now, "request_switch", "model:1:m", 1, 2)
	assert.Equal(t, "disabled", ignored.Delivery)
	for i := range 2 {
		addTestIncident(t, m, now, "no_backup", fmt.Sprintf("model:%d:m", i+1), 1, 2)
	}
	require.NoError(t, m.queueNotifications(now))
	sends := 0
	send := func(string, string, string) error { sends++; return nil }
	require.NoError(t, m.deliverNotification(now, send))
	require.NoError(t, m.deliverNotification(now.Add(time.Second), send))
	assert.Equal(t, 1, sends, "rate cap applies across groups and incidents")
	var queued Notification
	require.NoError(t, m.db.Where("status = ?", "pending").First(&queued).Error)
	require.NoError(t, m.db.Model(&queued).Updates(map[string]any{"status": "sending", "tries": 1, "due_at": now.Add(2 * time.Second).Unix()}).Error)
	require.NoError(t, m.db.Create(&NotificationDelivery{NotificationID: queued.ID, TryNumber: 1, StartedAt: now.Unix(), Status: "sending"}).Error)
	require.NoError(t, m.deliverNotification(now.Add(61*time.Second), send))
	var uncertain NotificationDelivery
	require.NoError(t, m.db.Where("notification_id = ? AND try_number = ?", queued.ID, 1).First(&uncertain).Error)
	assert.Equal(t, "unknown", uncertain.Status)
	assert.Contains(t, uncertain.Error, "may duplicate")
	assert.Equal(t, 2, sends)
	status, err := m.NotificationStatus(now.Add(62 * time.Second))
	require.NoError(t, err)
	assert.EqualValues(t, 1, status.UnknownLastHour)
	assert.EqualValues(t, 2, status.AcceptedLastHour)
}

// Called by the isolated real-database matrix after native preservation checks.
// SMTP is a local callback, while outbox transactions and migrations are real.
func verifyNotificationDatabaseContract(t *testing.T, m *Manager) {
	t.Helper()
	enableTestNotifications(t, m)
	now := time.Now()
	entity := "matrix-notifications:" + t.Name()
	first := addTestIncident(t, m, now, "request_switch", entity, 1, 2)
	addTestIncident(t, m, now, "request_switch", entity, 1, 2)
	status, err := m.NotificationStatus(now)
	require.NoError(t, err)
	for range int(status.UnbatchedEvents/100 + 1) {
		require.NoError(t, m.queueNotifications(now))
	}
	var link NotificationCaseEvent
	require.NoError(t, m.db.First(&link, "incident_id = ?", first.ID).Error)
	var items []Notification
	require.NoError(t, m.db.Where("case_id = ?", link.CaseID).Order("id ASC").Find(&items).Error)
	require.Len(t, items, 2)
	assert.EqualValues(t, 1, items[0].EventCount)
	assert.EqualValues(t, 1, items[1].EventCount)
	require.NoError(t, Migrate(m.db))
	require.NoError(t, m.queueNotifications(now))
	var count int64
	require.NoError(t, m.db.Model(&Notification{}).Where("case_id = ?", link.CaseID).Count(&count).Error)
	assert.EqualValues(t, 2, count)
	// Restrict older fixture notifications so this verifies a specific SMTP
	// claim/ack transaction without involving any configured external mailbox.
	require.NoError(t, m.db.Model(&Notification{}).Where("id <> ? AND status = ?", items[0].ID, "pending").Update("due_at", now.Add(time.Hour).Unix()).Error)
	require.NoError(t, m.deliverNotification(now, func(_, to, _ string) error { assert.Equal(t, "ops@example.invalid", to); return nil }))
	require.NoError(t, m.db.First(&items[0], items[0].ID).Error)
	assert.Equal(t, "smtp_accepted", items[0].Status)
	resend, err := m.ResendNotification(items[0].ID, 1, "matrix-resend", "")
	require.NoError(t, err)
	repeated, err := m.ResendNotification(items[0].ID, 1, "matrix-resend", "")
	require.NoError(t, err)
	assert.Equal(t, resend.ID, repeated.ID)
	var attempt NotificationDelivery
	require.NoError(t, m.db.Where("notification_id = ?", items[0].ID).First(&attempt).Error)
	assert.Equal(t, "smtp_accepted", attempt.Status)
}
