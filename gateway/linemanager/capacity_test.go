package linemanager

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCapacityKeepsUnknownGrowthAndBoundsSamples(t *testing.T) {
	verifyCapacity(t, testHealthManager(t))
}

func verifyCapacity(t *testing.T, m *Manager) {
	t.Helper()
	require.NoError(t, m.db.AutoMigrate(&CapacitySample{}))
	now := time.Unix(1800000000, 0).Truncate(time.Hour)
	require.NoError(t, m.db.Create(&Trace{ID: "capacity", CreatedAt: now.Unix(), Payload: "[]", Status: "success"}).Error)
	first, err := m.StorageCapacity(context.Background(), now)
	require.NoError(t, err)
	require.NotNil(t, first.DatabaseBytes)
	require.Nil(t, first.NetGrowthBytesPerDay)
	require.Positive(t, first.DiagnosticEstimatedBytes)
	require.NoError(t, m.CaptureCapacity(context.Background(), now))
	require.NoError(t, m.CaptureCapacity(context.Background(), now.Add(time.Minute)))
	var count int64
	require.NoError(t, m.db.Model(&CapacitySample{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	second, err := m.StorageCapacity(context.Background(), now.Add(2*time.Hour))
	require.NoError(t, err)
	require.NotNil(t, second.NetGrowthBytesPerDay)
	require.Zero(t, *second.NetGrowthBytesPerDay)
	require.Equal(t, first.DiagnosticEstimatedBytes, *second.ProjectedDiagnosticBytes30Days)
}

func TestCapacityCleanupDoesNotForecastNegativeStorage(t *testing.T) {
	result := StorageCapacity{ObservedAt: 7200, DiagnosticEstimatedBytes: 100}
	applyCapacityGrowth(&result, CapacitySample{Hour: 3600, DiagnosticBytes: 1000})
	require.Negative(t, *result.NetGrowthBytesPerDay)
	require.Zero(t, *result.ProjectedDiagnosticBytes30Days)
}

func TestMonitorRejectsMissingTokenUnknownAlertsAndRetriesSMTPFailure(t *testing.T) {
	token := strings.Repeat("m", 40)
	deliveries := 0
	h := &monitorHandler{tokenHash: sha256.Sum256([]byte(token)), recipients: "ops@example.invalid", send: func(_, _, body string) error {
		deliveries++
		require.NotContains(t, body, "https://attacker.invalid")
		if deliveries == 1 {
			return errors.New("transport failed")
		}
		return nil
	}}
	request := func(auth, payload string) int {
		r := httptest.NewRequest(http.MethodPost, "/alerts", strings.NewReader(payload))
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	valid := `{"status":"firing","alerts":[{"status":"firing","labels":{"alertname":"NewAPIDatabaseUnavailable"},"annotations":{"summary":"https://attacker.invalid"}}]}`
	require.Equal(t, 401, request("", valid))
	require.Equal(t, 404, func() int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/config", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(w, r)
		return w.Code
	}())
	require.Equal(t, 400, request("Bearer "+token, strings.ReplaceAll(valid, "NewAPIDatabaseUnavailable", "arbitrary")))
	require.Zero(t, deliveries)
	require.Equal(t, 503, request("Bearer "+token, valid))
	require.Equal(t, 204, request("Bearer "+token, valid))
	require.Equal(t, 429, request("Bearer "+token, valid))
	require.Equal(t, 2, deliveries)
}

func TestMonitorRecipientsCannotInjectHeaders(t *testing.T) {
	_, err := monitorRecipients("ops@example.invalid\r\nBcc: victim@example.invalid")
	require.Error(t, err)
	value, err := monitorRecipients("ops@example.invalid, admin@example.invalid")
	require.NoError(t, err)
	require.Equal(t, "ops@example.invalid;admin@example.invalid", value)
}
