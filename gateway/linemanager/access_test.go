package linemanager

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func authorizeDispatchFixture(t *testing.T, m *Manager, c *gin.Context) {
	t.Helper()
	require.NoError(t, m.db.AutoMigrate(&model.User{}, &model.Token{}))
	user := model.User{Username: "dispatch-" + common.NewRequestId(), Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, m.db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "fixture-" + common.NewRequestId(), Status: common.TokenStatusEnabled, ExpiredTime: -1, Group: "default"}
	require.NoError(t, m.db.Create(&token).Error)
	c.Set("id", user.Id)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
	common.SetContextKey(c, constant.ContextKeyTokenKey, token.Key)
	common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
}

// Exercised by the database matrix to check native reserved-word columns,
// soft deletion and freshly revoked token permissions on every dialect.
func verifyAccessDatabase(t *testing.T, m *Manager) {
	t.Helper()
	priorDB := model.DB
	model.DB = m.db
	defer func() { model.DB = priorDB }()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	authorizeDispatchFixture(t, m, c)
	userID, tokenID := c.GetInt("id"), common.GetContextKeyInt(c, constant.ContextKeyTokenId)
	defer func() {
		require.NoError(t, m.db.Unscoped().Delete(&model.Token{}, tokenID).Error)
		require.NoError(t, m.db.Unscoped().Delete(&model.User{}, userID).Error)
	}()
	r := &Request{context: context.Background(), Alias: "a", Group: "default"}
	require.NoError(t, r.RevalidateAccess(c))
	require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", tokenID).Updates(map[string]any{"model_limits_enabled": true, "model_limits": "b"}).Error)
	require.ErrorIs(t, r.RevalidateAccess(c), ErrAccessRevoked)
	require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", tokenID).Update("model_limits", "a").Error)
	require.NoError(t, r.RevalidateAccess(c))
	require.NoError(t, m.db.Delete(&model.User{}, userID).Error)
	require.ErrorIs(t, r.RevalidateAccess(c), ErrAccessRevoked)
}

func TestDispatchRechecksLiveTokenAndUserWithoutRepeatingQuotaChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *Manager)
		deny   bool
	}{
		{"own reservation exhausted balance remains authorized", func(t *testing.T, m *Manager) {
			require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", 1).Updates(map[string]any{"remain_quota": 0, "status": common.TokenStatusExhausted}).Error)
		}, false},
		{"token disabled", func(t *testing.T, m *Manager) {
			require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", 1).Update("status", common.TokenStatusDisabled).Error)
		}, true},
		{"token expires", func(t *testing.T, m *Manager) {
			require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", 1).Update("expired_time", time.Now().Unix()-1).Error)
		}, true},
		{"credential rotates", func(t *testing.T, m *Manager) {
			require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", 1).Updates(&model.Token{Key: "new-fixture-key"}).Error)
		}, true},
		{"owner changes", func(t *testing.T, m *Manager) {
			require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", 1).Update("user_id", 2).Error)
		}, true},
		{"alias permission removed", func(t *testing.T, m *Manager) {
			require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", 1).Updates(map[string]any{"model_limits_enabled": true, "model_limits": "different"}).Error)
		}, true},
		{"IP permission removed", func(t *testing.T, m *Manager) {
			require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", 1).Update("allow_ips", "10.0.0.0/8").Error)
		}, true},
		{"user disabled", func(t *testing.T, m *Manager) {
			require.NoError(t, m.db.Model(&model.User{}).Where("id = ?", 1).Update("status", common.UserStatusDisabled).Error)
		}, true},
		{"user deleted", func(t *testing.T, m *Manager) { require.NoError(t, m.db.Delete(&model.User{}, 1).Error) }, true},
		{"token deleted", func(t *testing.T, m *Manager) { require.NoError(t, m.db.Delete(&model.Token{}, 1).Error) }, true},
		{"token group changed", func(t *testing.T, m *Manager) {
			require.NoError(t, m.db.Model(&model.Token{}).Where("id = ?", 1).Updates(&model.Token{Group: "vip"}).Error)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := testHealthManager(t)
			require.NoError(t, m.db.AutoMigrate(&model.User{}, &model.Token{}))
			previous := model.DB
			model.DB = m.db
			t.Cleanup(func() { model.DB = previous })
			require.NoError(t, m.db.Create(&model.User{Id: 1, Username: "fixture", Status: common.UserStatusEnabled, Group: "default"}).Error)
			require.NoError(t, m.db.Create(&model.Token{Id: 1, UserId: 1, Key: "fixture-key", Status: common.TokenStatusEnabled, ExpiredTime: -1, ModelLimitsEnabled: true, ModelLimits: "a", Group: "default"}).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			c.Request.RemoteAddr = "192.0.2.4:1234"
			c.Set("id", 1)
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyTokenId, 1)
			common.SetContextKey(c, constant.ContextKeyTokenKey, "fixture-key")
			common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
			r := &Request{context: context.Background(), Alias: "a", Group: "default"}
			require.NoError(t, r.RevalidateAccess(c))
			tc.change(t, m)
			if tc.deny {
				assert.ErrorIs(t, r.RevalidateAccess(c), ErrAccessRevoked)
			} else {
				assert.NoError(t, r.RevalidateAccess(c))
			}
		})
	}
}

func TestPlaygroundDispatchRejectsRevokedSession(t *testing.T) {
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(&model.User{}, &model.UserSession{}))
	previous := model.DB
	model.DB = m.db
	t.Cleanup(func() { model.DB = previous })
	require.NoError(t, m.db.Create(&model.User{Id: 1, Username: "fixture", Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}).Error)
	require.NoError(t, m.db.Create(&model.UserSession{SID: "fixture", UserID: 1, Status: model.UserSessionStatusActive, Version: 1, UserAuthVersion: 1, RefreshHash: "unused", ExpiresAt: time.Now().Unix() + 100}).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/pg/chat/completions", nil)
	c.Set("id", 1)
	c.Set("session_id", "fixture")
	c.Set("session_version", int64(1))
	c.Set("auth_version", int64(1))
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	r := &Request{context: context.Background(), Alias: "a", Group: "default"}
	require.NoError(t, r.RevalidateAccess(c))
	require.NoError(t, m.db.Model(&model.UserSession{}).Where("sid = ?", "fixture").Update("revoked_at", time.Now().Unix()).Error)
	assert.ErrorIs(t, r.RevalidateAccess(c), ErrAccessRevoked)
}

func TestDispatchDatabaseFailureIsUnavailableRatherThanReportedRevocation(t *testing.T) {
	m := testHealthManager(t)
	previous := model.DB
	model.DB = m.db
	t.Cleanup(func() { model.DB = previous })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	authorizeDispatchFixture(t, m, c)
	r := &Request{context: context.Background(), Alias: "a", Group: "default"}
	require.NoError(t, r.RevalidateAccess(c))
	require.NoError(t, m.db.Migrator().DropTable(&model.Token{}))
	assert.ErrorIs(t, r.RevalidateAccess(c), ErrAccessVerificationUnavailable)
}
