package linemanager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

func TestNotificationIngestionKeepsCommittedProgressWhenBudgetEnds(t *testing.T) {
	m := testHealthManager(t)
	enableTestNotifications(t, m)
	now := time.Now()
	first := addTestIncident(t, m, now, "request_switch", "model:9:m", 1, 2)
	second := addTestIncident(t, m, now, "request_switch", "model:9:m", 1, 2)
	addTestIncident(t, m, now, "request_switch", "model:9:m", 1, 2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, m.db.Callback().Create().Before("gorm:create").Register("test:notification-budget", func(tx *gorm.DB) {
		if link, ok := tx.Statement.Dest.(*NotificationCaseEvent); ok && link.IncidentID == second.ID {
			cancel()
			tx.AddError(context.Canceled)
		}
	}))
	require.NoError(t, m.queueNotificationsContext(ctx, now))
	require.NoError(t, m.db.Callback().Create().Remove("test:notification-budget"))
	var cursor NotificationCursor
	require.NoError(t, m.db.First(&cursor, 1).Error)
	assert.Equal(t, first.ID, cursor.LastID, "the earlier event commits even though the following transaction was cancelled")
	var count int64
	require.NoError(t, m.db.Model(&NotificationCaseEvent{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, m.queueNotifications(now))
	require.NoError(t, m.db.Model(&NotificationCaseEvent{}).Count(&count).Error)
	assert.EqualValues(t, 3, count, "the next tick resumes exactly after the last committed event")
	var item NotificationCase
	require.NoError(t, m.db.First(&item).Error)
	assert.EqualValues(t, 3, item.EventCount, "the cancelled event cannot increment its case twice")
}

func TestNotificationSubscriptionsMigrateAliasesAndRejectUnknown(t *testing.T) {
	m := testHealthManager(t)
	cfg := m.Snapshot().Config
	cfg.Notifications.Enabled = true
	cfg.Notifications.Recipients = []string{"ops@example.invalid"}
	cfg.Notifications.Events = []string{"disabled", "fault_switch", "request_switch"}
	require.NoError(t, validateNotifications(cfg.Notifications))
	for _, kind := range []string{"automatic_penalty", "request_switch"} {
		require.Len(t, notificationGroups(cfg.Notifications, kind), 1)
	}
	NormalizeNotificationSubscriptions(&cfg)
	assert.Equal(t, []string{"automatic_penalty", "request_switch"}, cfg.Notifications.Events)
	cfg.Notifications.Events = []string{"looks_valid_but_never_emitted"}
	require.ErrorContains(t, validateNotifications(cfg.Notifications), "unknown notification event")
}

func TestNotificationIncidentDurableReplayIsIdempotent(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("LINE_DIAGNOSTIC_SPOOL_DIR", directory)
	m := testHealthManager(t)
	enableTestNotifications(t, m)
	require.NoError(t, m.db.Migrator().DropTable(&Incident{}))
	previous := Attempt{Number: 1, ChannelID: 1, Model: "model", LineID: "line", Error: "Authorization=hidden-secret", Quality: "failure"}
	current := Attempt{Number: 2, ChannelID: 2, Model: "model", LineID: "line", Success: true}
	m.RecordSwitchWithContext("durable-switch", previous, current, "channel:1", 4, 2)
	m.RecordNoBackupWithContext("durable-empty", "channel:1", "api_key=another-hidden", 4, 2)
	require.NoError(t, m.FlushObservations(t.Context()))
	assert.Equal(t, 2, m.SpoolStatus().Pending)
	files, err := os.ReadDir(directory)
	require.NoError(t, err)
	backup := map[string][]byte{}
	for _, file := range files {
		if validSpoolFilename(file.Name()) {
			data, readErr := os.ReadFile(filepath.Join(directory, file.Name()))
			require.NoError(t, readErr)
			backup[file.Name()] = data
			assert.NotContains(t, string(data), "hidden-secret")
			assert.NotContains(t, string(data), "another-hidden")
		}
	}
	require.NoError(t, m.db.AutoMigrate(&Incident{}))
	require.NoError(t, m.ReplayTraceSpool(10))
	var events []Incident
	require.NoError(t, m.db.Find(&events).Error)
	require.Len(t, events, 2)
	for _, event := range events {
		assert.Equal(t, "pending", event.Delivery)
		assert.Contains(t, event.Recipients, "ops@example.invalid")
	}
	for name, data := range backup {
		require.NoError(t, os.WriteFile(filepath.Join(directory, name), data, 0600))
	}
	restarted, err := Open(m.db)
	require.NoError(t, err)
	require.NoError(t, restarted.ReplayTraceSpool(10))
	var count int64
	require.NoError(t, m.db.Model(&Incident{}).Count(&count).Error)
	assert.EqualValues(t, 2, count, "uncertain commit replay must not duplicate alerts")
	require.NoError(t, m.queueNotifications(time.Now()))
	require.NoError(t, m.db.Model(&Notification{}).Count(&count).Error)
	assert.EqualValues(t, 1, count, "only queue synthetic events; never call external SMTP")
}

func TestNotificationLateSwitchJoinsResolvedCaseWithoutRegressingEpoch(t *testing.T) {
	m := testHealthManager(t)
	now := time.Now()
	addTestIncident(t, m, now, "automatic_penalty", "channel:7", 4, 2)
	require.NoError(t, m.queueNotifications(now))
	var first NotificationCase
	require.NoError(t, m.db.First(&first).Error)
	event := addTestIncident(t, m, now.Add(time.Second), "recovered", "channel:7", 5, 2)
	detail, err := common.Marshal(map[string]any{"entity_key": "channel:7", "epoch": 5, "rule_version": 2, "before": "disabled", "after": "available"})
	require.NoError(t, err)
	require.NoError(t, m.db.Model(&event).Update("detail", string(detail)).Error)
	require.NoError(t, m.queueNotifications(now.Add(time.Second)))
	addTestIncident(t, m, now, "request_switch", "channel:7", 4, 2)
	require.NoError(t, m.queueNotifications(now.Add(2*time.Second)))
	var cases []NotificationCase
	require.NoError(t, m.db.Find(&cases).Error)
	require.Len(t, cases, 1)
	assert.Equal(t, first.ID, cases[0].ID)
	assert.Equal(t, "resolved", cases[0].Status)
	assert.EqualValues(t, 5, cases[0].ActiveEpoch)
	assert.EqualValues(t, 3, cases[0].EventCount)
}

func enableTestNotifications(t *testing.T, m *Manager) {
	t.Helper()
	snapshot := m.Snapshot()
	snapshot.Config.Notifications.Enabled = true
	snapshot.Config.Notifications.Recipients = []string{"ops@example.invalid"}
	snapshot.Config.Notifications.Events = notificationEventKinds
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
		addTestIncident(t, m, now, "probe_requested", "model:1:ExactModel", 4, 2)
	}
	require.NoError(t, m.queueNotifications(now))
	var notifications []Notification
	require.NoError(t, m.db.Order("id ASC").Find(&notifications).Error)
	require.Len(t, notifications, 1)
	assert.EqualValues(t, 6, notifications[0].EventCount)
	assert.Equal(t, now.Add(6*time.Hour).Unix(), notifications[0].DueAt)
	for _, fixture := range []struct {
		kind, key string
		epoch     uint64
		version   int64
	}{
		{"no_backup", "model:1:ExactModel", 4, 2},
		{"probe_requested", "model:1:exactmodel", 4, 2},
		{"probe_requested", "model:1:ExactModel", 4, 3},
		{"probe_requested", "model:1:ExactModel", 8, 2},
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
	require.Len(t, notifications, 1)
	assert.EqualValues(t, 10, notifications[0].EventCount)
	status, err := m.NotificationStatus(now.Add(time.Minute))
	require.NoError(t, err)
	assert.EqualValues(t, 1, status.Pending)
	assert.EqualValues(t, 60, status.OldestPendingSeconds)
	assert.Zero(t, status.UnbatchedEvents)
}

func TestNotificationRecordsLineOnlyFallback(t *testing.T) {
	m := testHealthManager(t)
	previous := Attempt{ChannelID: 1, Model: "m", LineID: "primary", Quality: "failure"}
	current := Attempt{ChannelID: 1, Model: "m", LineID: "backup", Quality: "success", Success: true}
	m.RecordSwitchWithContext("line-switch", previous, current, "route_candidate:test", 1, 1)
	require.NoError(t, m.FlushObservations(t.Context()))
	var events []Incident
	require.NoError(t, m.db.Find(&events).Error)
	require.Len(t, events, 1)
	_, body := incidentMail(events[0])
	assert.Contains(t, body, "线路 primary")
	assert.Contains(t, body, "线路 backup")
	current.LineID = previous.LineID
	m.RecordSwitchWithContext("same-candidate", previous, current, "route_candidate:test", 1, 1)
	require.NoError(t, m.FlushObservations(t.Context()))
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
	addTestIncident(t, m, now, "probe_requested", "model:1:m", 1, 2)
	require.NoError(t, m.queueNotifications(now))
	now = now.Add(6 * time.Hour)
	sends := 0
	send := func(subject, to, body string) error {
		sends++
		assert.Equal(t, "ops@example.invalid", to)
		assert.Contains(t, body, "事件时间（UTC+8）")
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
	snapshot.Config.Notifications = NotificationsConfig{Enabled: true, MaxRetries: 3, MaxPerMinute: 1, Groups: []NotificationGroup{{ID: "escalation", Enabled: true, Recipients: []string{"ops@example.invalid"}, Events: []string{"service_impact"}}}}
	_, err := m.Publish(snapshot.Revision, snapshot.Config, 1, "subscription")
	require.NoError(t, err)
	now := time.Unix(1900000000, 0)
	ignored := addTestIncident(t, m, now, "request_switch", "model:1:m", 1, 2)
	assert.Equal(t, "disabled", ignored.Delivery)
	for i := range 2 {
		addTestIncident(t, m, now, "service_impact", fmt.Sprintf("model:%d:m", i+1), 1, 2)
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
	require.NoError(t, m.checkMailImpact(context.Background(), time.Now()))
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
	require.Len(t, items, 1)
	assert.EqualValues(t, 2, items[0].EventCount)
	assert.Equal(t, now.Add(6*time.Hour).Unix(), items[0].DueAt)
	require.NoError(t, Migrate(m.db))
	require.NoError(t, m.queueNotifications(now))
	var count int64
	require.NoError(t, m.db.Model(&Notification{}).Where("case_id = ?", link.CaseID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	// Restrict older fixture notifications so this verifies a specific SMTP
	// claim/ack transaction without involving any configured external mailbox.
	require.NoError(t, m.db.Model(&Notification{}).Where("id <> ? AND status = ?", items[0].ID, "pending").Update("due_at", now.Add(7*time.Hour).Unix()).Error)
	require.NoError(t, m.deliverNotification(now.Add(6*time.Hour), func(_, to, _ string) error { assert.Equal(t, "ops@example.invalid", to); return nil }))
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
	var epochLink NotificationCaseEpoch
	require.NoError(t, m.db.First(&epochLink, "case_id = ?", link.CaseID).Error)
	incident := Incident{CreatedAt: now.Unix(), Kind: "no_backup", Key: entity, RequestID: "matrix-durable", Detail: `{"reason":"matrix"}`, Delivery: "disabled"}
	eventID := notificationHash("matrix-durable:" + t.Name())
	require.NoError(t, m.restoreIncident(eventID, incident))
	require.NoError(t, m.restoreIncident(eventID, incident))
	require.NoError(t, Migrate(m.db))
	require.NoError(t, m.restoreIncident(eventID, incident))
	require.NoError(t, m.db.Model(&Incident{}).Where("request_id = ?", "matrix-durable").Count(&count).Error)
	assert.EqualValues(t, 1, count, "receipt uniqueness survives repeat migration and replay")
	incident.Detail = `{"reason":"conflicting"}`
	require.ErrorIs(t, m.restoreIncident(eventID, incident), ErrDiagnosticConflict)
	require.NoError(t, m.db.Model(&NotificationCase{}).Where("id = ?", link.CaseID).Update("details_expired", true).Error)
	_, err = m.ResendNotification(items[0].ID, 1, "matrix-expired-resend", "")
	require.ErrorContains(t, err, "expired")
}

func TestSwitchMailDigestPreservesAllEventsSubscription(t *testing.T) {
	m := testHealthManager(t)
	enableTestNotifications(t, m)
	now := time.Now()
	cfg := m.Snapshot()
	cfg.Config.Notifications.Events = []string{"no_backup"}
	_, err := m.Publish(cfg.Revision, cfg.Config, 1, "default events")
	require.NoError(t, err)
	assert.Equal(t, "disabled", addTestIncident(t, m, now, "request_switch", "route_candidate:abc", 1, 2).Delivery)
	cfg = m.Snapshot()
	cfg.Config.Notifications.Events = nil
	_, err = m.Publish(cfg.Revision, cfg.Config, 1, "subscribe")
	require.NoError(t, err)
	for range 30 {
		addTestIncident(t, m, now, "request_switch", "route_candidate:abc", 1, 2)
	}
	addTestIncident(t, m, now, "service_impact", "route_candidate:abc", 1, 2)
	require.NoError(t, m.queueNotifications(now))
	var items []Notification
	require.NoError(t, m.db.Order("id ASC").Find(&items).Error)
	require.Len(t, items, 2)
	assert.EqualValues(t, 30, items[0].EventCount)
	assert.Equal(t, now.Add(6*time.Hour).Unix(), items[0].DueAt)
	assert.Equal(t, now.Unix(), items[1].DueAt)
	events, err := m.notificationEvents(items[0].ID)
	require.NoError(t, err)
	subject, body := notificationMail(items[0], events)
	assert.Contains(t, subject, "运行汇总")
	assert.NotContains(t, subject, "route_candidate")
	assert.Contains(t, body, "渠道 1")
	assert.Contains(t, body, "渠道 2")
	assert.Contains(t, body, "成功 30 次")
	require.NoError(t, m.db.Create(&Trace{ID: "fixture", Status: "failed", AttemptsCount: 3, CompleteMS: 4200}).Error)
	// A successful fallback attempt can precede a terminal error. Include both pieces of evidence.
	var subjects []string
	send := func(title, to, html string) error {
		subjects = append(subjects, title)
		if titleContains := strings.Contains(title, "运行汇总"); titleContains {
			assert.Contains(t, html, "最终成功 0 个，失败 1 个")
		}
		return nil
	}
	require.NoError(t, m.deliverNotification(now.Add(6*time.Hour), send))
	require.NoError(t, m.deliverNotification(now.Add(6*time.Hour), send))
	require.Len(t, subjects, 2)
	assert.Contains(t, subjects[1], "运行汇总")
	cfg.Config.Notifications.Events = []string{"no_backup"}
	_, selected, err := activeNotificationRecipients(cfg.Config.Notifications, items[0], events)
	require.NoError(t, err)
	assert.Empty(t, selected)
}

func TestImpactMailThresholdEscalationAndQuietWindow(t *testing.T) {
	m := testHealthManager(t)
	enableTestNotifications(t, m)
	now := time.Now().Truncate(time.Second)
	write := func(id, status, quality, group string, httpStatus int, unavailable bool) {
		t.Helper()
		tr := Trace{ID: id, Alias: "入口", LineID: "主线", GroupName: group, Status: status, CreatedAt: now.Unix(), ClosedNS: now.UnixNano(), AttemptsCount: 1}
		if unavailable {
			tr.Error = routekit.ErrExhausted.Error()
			tr.AttemptsCount = 0
		} else {
			model := "故障模型"
			if status == "success" {
				model = "承接模型"
			}
			require.NoError(t, m.db.Create(&AttemptRecord{ID: id + "a", TraceID: id, Attempt: Attempt{Number: 1, LineID: "候选线", Model: model, ChannelID: 11, ChannelName: "一号", UpstreamStatus: httpStatus, Quality: quality}}).Error)
		}
		require.NoError(t, m.db.Create(&tr).Error)
	}
	check := func(n int) {
		t.Helper()
		require.NoError(t, m.checkMailImpact(context.Background(), now))
		var count int64
		require.NoError(t, m.db.Model(&Incident{}).Where("kind = ?", "service_impact").Count(&count).Error)
		require.EqualValues(t, n, count)
	}
	write("1", "failed", "failure", "甲", 500, false)
	write("2", "interrupted", "failure", "甲", 503, false)
	write("3", "failed", "caller_error", "甲", 400, false)
	write("4", "failed", "failure", "乙", 503, false)
	check(0)
	write("5", "failed", "failure", "甲", 503, false)
	write("6", "success", "success", "甲", 200, false)
	check(1)
	check(1)
	write("7", "failed", "failure", "甲", 401, false)
	write("8", "success", "success", "甲", 200, false)
	check(2)
	write("9", "failed", "", "甲", 0, true)
	check(3)
	check(3)
	now = now.Add(301 * time.Second)
	check(3)
	write("10", "failed", "", "甲", 0, true)
	check(4)
	addTestIncident(t, m, now, "request_switch", "另一条线路", 1, 2)
	require.NoError(t, m.queueNotifications(now))
	var items []Notification
	require.NoError(t, m.db.Order("id ASC").Find(&items).Error)
	require.Len(t, items, 5)
	require.NoError(t, m.db.Model(&Notification{}).Where("mail_class = ?", "digest").Update("due_at", now.Add(-time.Hour).Unix()).Error)
	require.NoError(t, m.deliverNotification(now, func(subject, to, body string) error {
		assert.Contains(t, subject, "【需要处理】")
		assert.Contains(t, body, "入口")
		assert.Contains(t, body, "失败 2 个、响应中断 1 个")
		assert.Contains(t, body, "故障模型")
		assert.Contains(t, body, "承接模型")
		assert.Contains(t, body, "窗口内首次记录异常")
		assert.Contains(t, body, "自动探测")
		assert.Contains(t, body, "/model-operations/detail?")
		assert.Contains(t, body, "/usage-logs/common?requestId=5")
		return nil
	}))
}

func TestDigestProbeResultsLast(t *testing.T) {
	events := []Incident{{Kind: "probe_completed", Detail: "success"}, {Kind: "request_switch", Detail: `{}`}, {Kind: "probe_completed", Detail: "failure"}}
	title, body := notificationMail(Notification{MailClass: "digest"}, events)
	assert.Contains(t, title, "运行汇总")
	assert.Contains(t, body, "成功 1 次，失败 1 次")
	assert.Greater(t, strings.LastIndex(body, "<b>探测"), strings.LastIndex(body, "换线后的尝试"))
	assert.True(t, notificationSubscribed([]string{"probe_requested"}, "probe_completed"))
}

func TestImpactMailProbeStartAndSchedule(t *testing.T) {
	m := testHealthManager(t)
	cfg := m.Snapshot().Config
	cfg.Recovery.Enabled = true
	cfg.Policies = HealthPolicies{}
	impact := mailImpact{Level: 1, Alias: "entry", FaultLine: "backup", FaultModel: "upstream", ChannelID: 7, FirstFaultAt: 100}
	key := HealthEntity{Scope: "model", ChannelID: 7, Model: "upstream"}.Key()
	require.NoError(t, m.db.Create(&StateRecord{Key: key, Scope: "model", ChannelID: 7, Model: "upstream", Status: "disabled", NextProbe: 180}).Error)
	require.NoError(t, m.db.Create(&ProbeTask{ID: "auto", Mode: "recovery", Key: key}).Error)
	require.NoError(t, m.db.Create(&ProbeTask{ID: "manual", Manual: true, Key: key}).Error)
	for _, row := range []ProbeAttempt{
		{ID: "old", TaskID: "auto", LineID: "backup", CreatedAt: 99},
		{ID: "manual", TaskID: "manual", LineID: "backup", CreatedAt: 101},
		{ID: "other", TaskID: "auto", LineID: "other", CreatedAt: 102},
		{ID: "first", TaskID: "auto", LineID: "backup", CreatedAt: 103},
	} {
		row.ChannelID, row.Model, row.Alias = 7, "upstream", "entry"
		require.NoError(t, m.db.Create(&row).Error)
	}
	body := impact.probeSummary(m.db, cfg)
	assert.Contains(t, body, mailTime(103))
	assert.Contains(t, body, mailTime(180))
	cfg.AutomaticProbesPaused = true
	assert.Contains(t, impact.probeSummary(m.db, cfg), "全局已暂停")
	impact.Level = 3
	assert.Contains(t, impact.probeSummary(m.db, cfg), "未选出上游")
}

func TestLastBackupCountsReachableConfiguredModels(t *testing.T) {
	model := []routekit.Model{{Name: "m", Enabled: true}}
	primary := routekit.Line{Enabled: true, Fallbacks: []string{"backup"}, Pools: []routekit.Pool{{Alias: "m", Channels: []routekit.Channel{{ID: 1, Enabled: true, Models: model}}}}}
	backup := routekit.Line{Enabled: true, Pools: []routekit.Pool{{Alias: "m", Channels: []routekit.Channel{{ID: 2, Enabled: true, Models: model}}}}}
	lines := map[string]routekit.Line{"primary": primary, "backup": backup}
	assert.True(t, onlyBackup(lines, "primary", "m", 1, 2))
	backup.Pools[0].Channels = append(backup.Pools[0].Channels, routekit.Channel{ID: 3, Enabled: true, Models: model})
	assert.False(t, onlyBackup(lines, "primary", "m", 1, 2))
}
