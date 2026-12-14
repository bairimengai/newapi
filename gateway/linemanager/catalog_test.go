package linemanager

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"local/newapi/routekit"
)

func TestModelCatalogDirectAndAliasAccess(t *testing.T) {
	manager := testHealthManager(t)
	db := manager.db
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	oldManager, oldDB, oldGuard := Default, model.DB, model.CheckChannelNames
	Default, model.DB, model.CheckChannelNames = manager, db, CheckChannelNames
	t.Cleanup(func() { Default, model.DB, model.CheckChannelNames = oldManager, oldDB, oldGuard })
	channels := []model.Channel{
		{Id: 1, Name: "first", Models: "real", Group: "alpha", Status: 1, Key: "fixture"},
		{Id: 2, Name: "second", Models: "real", Group: "alpha,beta", Status: 1, Key: "fixture"},
		{Id: 3, Name: "third", Models: "other", Group: "beta", Status: 1, Key: "fixture"},
	}
	for _, ch := range channels {
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}
	cfg := manager.Snapshot().Config
	cfg.ModelOrder = map[string][]int{"real": {2, 1}}
	cfg.Routing.Bindings.Global = "legacy"
	cfg.Routing.Lines = []routekit.Line{{ID: "legacy", Enabled: true, Budget: routekit.DefaultBudget(), Pools: []routekit.Pool{{Alias: "shared", Mode: routekit.Sequential, Channels: []routekit.Channel{
		{ID: 1, Enabled: true, Weight: 1, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "real", Enabled: true}}},
		{ID: 3, Enabled: true, Weight: 1, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "other", Enabled: true}}},
	}}}}}
	snapshot, err := manager.Publish(manager.Snapshot().Revision, cfg, 1, "catalog")
	require.NoError(t, err)
	for _, group := range []string{"alpha", "beta"} {
		names, aliases, err := ModelCatalog([]string{group})
		require.NoError(t, err)
		require.Contains(t, names, "real")
		require.Equal(t, []string{"shared"}, aliases)
	}
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 1).Update("group", "beta").Error)
	_, aliases, err := ModelCatalog([]string{"alpha"})
	require.NoError(t, err)
	require.Empty(t, aliases)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 1).Update("group", "alpha").Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/pg/chat/completions", nil)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "alpha")
	selected, err := Begin(c, "real", []string{"alpha"})
	require.NoError(t, err)
	require.Nil(t, selected)
	for retry, want := range []int{2, 1} {
		selected, _, err := service.CacheGetRandomSatisfiedChannel(&service.RetryParam{Ctx: c, TokenGroup: "alpha", ModelName: "real", Retry: &retry})
		require.NoError(t, err)
		require.NotNil(t, selected)
		require.Equal(t, want, selected.Id)
	}
	require.ErrorIs(t, CheckChannelNames(db, []model.Channel{{Models: "shared"}}), errNameConflict)
	cfg.Routing.Lines[0].Pools[0].Alias = "real"
	_, err = manager.Publish(snapshot.Revision, cfg, 1, "conflict")
	require.ErrorIs(t, err, errNameConflict)
	require.Equal(t, snapshot.Revision, manager.Snapshot().Revision)
}
