package linemanager

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPresetOwnershipIdempotencyAndCredentialExclusion(t *testing.T) {
	assertPresetOperations(t, testHealthManager(t))
}

// Called by the real SQLite/MySQL/PostgreSQL fresh + upgrade matrix as well.
func assertPresetOperations(t *testing.T, manager *Manager) {
	t.Helper()
	previous := Default
	before := manager.Snapshot()
	Default = manager
	t.Cleanup(func() { Default = previous })
	require.NoError(t, manager.db.AutoMigrate(presetModels()...))
	require.NoError(t, manager.db.AutoMigrate(presetModels()...))
	router := gin.New()
	group := router.Group("/presets-test", func(c *gin.Context) {
		actor, _ := strconv.Atoi(c.GetHeader("X-Test-Actor"))
		c.Set("id", actor)
	})
	RegisterPresets(group)
	request := func(actor int, method, path string, body any) (int, []byte) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("X-Test-Actor", strconv.Itoa(actor))
			router.ServeHTTP(w, r)
		})
		response := matrixHTTP(t, handler, method, "/presets-test/presets"+path, body)
		return response.Code, response.Body.Bytes()
	}
	payload := map[string]any{
		"client_id": "preset-private-retry", "name": "Low cost", "description": "private example", "visibility": "private", "source_revision": 1,
		"key": "usable-secret-must-not-persist",
		"routing": map[string]any{
			"lines":    []any{map[string]any{"id": "preset-test", "version": 1, "enabled": true, "budget": map[string]int{}, "pools": []any{map[string]any{"alias": "a", "mode": "sequential", "channels": []any{map[string]any{"id": 1, "enabled": true, "priority": 0, "weight": 1, "key": "usable-secret-must-not-persist", "model_mode": "rotate", "models": []any{map[string]any{"name": "explicit-model", "enabled": true}}}}}}}},
			"bindings": map[string]any{"global": "preset-test"},
		},
	}
	status, _ := request(0, http.MethodPost, "", payload)
	require.Equal(t, http.StatusUnauthorized, status)
	status, body := request(1, http.MethodPost, "", payload)
	require.Equal(t, http.StatusOK, status, string(body))
	var saved struct {
		Data LinePreset `json:"data"`
	}
	require.NoError(t, common.Unmarshal(body, &saved))
	privateID := saved.Data.ID
	assert.True(t, saved.Data.CanDelete)
	status, body = request(1, http.MethodPost, "", payload)
	require.Equal(t, http.StatusOK, status, string(body))
	require.NoError(t, common.Unmarshal(body, &saved))
	assert.Equal(t, privateID, saved.Data.ID, "retry returns the immutable first snapshot")
	var stored LinePreset
	require.NoError(t, manager.db.First(&stored, privateID).Error)
	assert.NotContains(t, string(stored.Payload), "usable-secret")
	assert.NotContains(t, string(stored.Payload), `"key"`)
	status, _ = request(2, http.MethodGet, "/"+strconv.FormatInt(privateID, 10), nil)
	assert.Equal(t, http.StatusNotFound, status)
	status, body = request(2, http.MethodGet, "", nil)
	require.Equal(t, http.StatusOK, status)
	var listed struct {
		Data struct {
			Items []LinePreset `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(body, &listed))
	assert.Empty(t, listed.Data.Items)
	payload["client_id"] = "preset-shared"
	payload["visibility"] = "admins"
	status, body = request(1, http.MethodPost, "", payload)
	require.Equal(t, http.StatusOK, status, string(body))
	require.NoError(t, common.Unmarshal(body, &saved))
	sharedID := saved.Data.ID
	sharedPath := "/" + strconv.FormatInt(sharedID, 10)
	status, body = request(2, http.MethodGet, sharedPath, nil)
	require.Equal(t, http.StatusOK, status, string(body))
	assert.Contains(t, string(body), "explicit-model")
	assert.NotContains(t, string(body), "usable-secret")
	for range 2 {
		status, body = request(2, http.MethodPut, sharedPath+"/favorite", map[string]bool{"favorite": true})
		require.Equal(t, http.StatusOK, status, string(body))
	}
	var favorites int64
	require.NoError(t, manager.db.Model(&LinePresetFavorite{}).Where("preset_id = ?", sharedID).Count(&favorites).Error)
	assert.EqualValues(t, 1, favorites)
	status, body = request(2, http.MethodGet, "", nil)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, common.Unmarshal(body, &listed))
	require.Len(t, listed.Data.Items, 1)
	assert.True(t, listed.Data.Items[0].Favorite)
	assert.False(t, listed.Data.Items[0].CanDelete)
	status, _ = request(2, http.MethodDelete, sharedPath, nil)
	assert.Equal(t, http.StatusNotFound, status)
	status, body = request(1, http.MethodDelete, sharedPath, nil)
	require.Equal(t, http.StatusOK, status, string(body))
	require.NoError(t, manager.db.Model(&LinePresetFavorite{}).Where("preset_id = ?", sharedID).Count(&favorites).Error)
	assert.Zero(t, favorites)
	status, _ = request(2, http.MethodPut, sharedPath+"/favorite", map[string]bool{"favorite": true})
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, before, manager.Snapshot(), "preset operations do not publish routing")
}
