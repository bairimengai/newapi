package linemanager

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"local/newapi/healthkit"
	"local/newapi/routekit"
)

type nativeIndexSnapshot struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique"`
	Primary bool     `json:"primary"`
}

func TestQuickConnectCreatesIsolatedRouteAndRetries(t *testing.T) {
	m := testHealthManager(t)
	require.NoError(t, m.db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.Token{}, &model.Option{}))
	before := m.Snapshot()
	in := connectInput{BaseURL: "https://example.com", Key: "fixture-only", Group: "example-group", Alias: "quick-fixture", Models: []string{"first", "second"}, RequestID: "request-123"}
	require.NoError(t, in.validate())
	_, err := m.createConnection(in, 1)
	require.ErrorContains(t, err, "QUICK_CONNECT_PRICE_REQUIRED")
	assert.Equal(t, before.Revision, m.Snapshot().Revision)
	var count int64
	require.NoError(t, m.db.Model(&model.Option{}).Count(&count).Error)
	assert.Zero(t, count, "price prompt must roll back group creation")
	price := 0.01
	in.Price = &price
	result, err := m.createConnection(in, 1)
	require.NoError(t, err)
	after := m.Snapshot()
	assert.Equal(t, before.Config.Routing.Bindings.Global, after.Config.Routing.Bindings.Global)
	assert.Equal(t, in.Group, after.Config.Routing.Bindings.Groups[in.Group])
	pool := after.Config.Routing.Lines[len(after.Config.Routing.Lines)-1].Pools[0]
	require.Len(t, pool.Channels, 1)
	require.Len(t, pool.Channels[0].Models, 2)
	assert.Equal(t, "second", pool.Channels[0].Models[1].Name)
	var token model.Token
	require.NoError(t, m.db.First(&token, result.TokenID).Error)
	assert.Equal(t, in.Group, token.Group)
	assert.Equal(t, in.Alias, token.ModelLimits)
	again, err := m.createConnection(in, 1)
	require.NoError(t, err)
	assert.Equal(t, result, again)
	assert.Equal(t, after.Revision, m.Snapshot().Revision)
	in.RequestID = "different-request"
	_, err = m.createConnection(in, 1)
	require.Error(t, err)
	assert.Equal(t, after.Revision, m.Snapshot().Revision)
}

type nativeBaseline struct {
	Source  string                           `json:"source"`
	User    model.User                       `json:"user"`
	Channel model.Channel                    `json:"channel"`
	Token   model.Token                      `json:"token"`
	Log     model.Log                        `json:"log"`
	Indexes map[string][]nativeIndexSnapshot `json:"indexes"`
}

// This test never drops a database. scripts/test-databases.ps1 creates isolated
// schemas and invokes this binary once per dialect/scenario. Upgrade fixtures
// are produced by the independently compiled official rc.51 migration code.
func TestStoreIntegration(t *testing.T) {
	if os.Getenv("NEWAPI_MATRIX_ALLOW") != "isolated-fixtures" {
		t.Skip("run scripts/test-databases.ps1 against isolated fixture databases")
	}
	engine, scenario := os.Getenv("NEWAPI_MATRIX_ENGINE"), os.Getenv("NEWAPI_MATRIX_SCENARIO")
	require.Contains(t, []string{"sqlite", "mysql", "postgres"}, engine)
	require.Contains(t, []string{"fresh", "upgrade", "extension"}, scenario)
	common.IsMasterNode = true
	common.DebugEnabled = false
	common.MemoryCacheEnabled = false
	if path := os.Getenv("SQLITE_PATH"); path != "" {
		common.SQLitePath = path
	}
	oldDefault := Default
	t.Cleanup(func() {
		Default = oldDefault
		if model.DB != nil {
			assert.NoError(t, model.CloseDB())
		}
	})

	var dialector gorm.Dialector
	switch engine {
	case "sqlite":
		dialector = sqlite.Open(common.SQLitePath)
	case "mysql":
		dialector = mysql.Open(os.Getenv("SQL_DSN"))
	case "postgres":
		dialector = postgres.Open(os.Getenv("SQL_DSN"))
	}
	before, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	previousHadAttemptIndex := false
	if scenario == "extension" {
		require.True(t, before.Migrator().HasTable(&ConfigHead{}))
		previousHadAttemptIndex = before.Migrator().HasTable(&AttemptRecord{})
		if previousHadAttemptIndex {
			// Older indexed releases may lack phase; lines.3 already has it.
			// Preserve both representations instead of assuming the older schema.
			var priorRows int64
			require.NoError(t, before.Model(&AttemptRecord{}).Where("trace_id = ?", "prior-extension-upgrade").Count(&priorRows).Error)
			require.EqualValues(t, 2, priorRows)
		}
	} else {
		require.False(t, before.Migrator().HasTable(&ConfigHead{}), "fixture must not contain an earlier enhanced installation")
	}
	if scenario == "fresh" {
		tables, err := before.Migrator().GetTables()
		require.NoError(t, err)
		require.Empty(t, tables, "fresh scenario must begin with a genuinely empty database")
	}
	connection, err := before.DB()
	require.NoError(t, err)
	require.NoError(t, connection.Close())
	baseline := nativeBaseline{}
	if scenario == "upgrade" || scenario == "extension" {
		data, err := os.ReadFile(os.Getenv("NEWAPI_MATRIX_BASELINE"))
		require.NoError(t, err)
		require.NoError(t, common.Unmarshal(data, &baseline))
		require.Equal(t, "official v1.0.0-rc.51 model.InitDB + model.InitLogDB", baseline.Source)
	}
	require.NoError(t, model.InitDB())
	require.NoError(t, model.InitLogDB())
	if scenario == "fresh" {
		baseline = seedNativeFixture(t)
	}
	assertNativeFixture(t, baseline)
	manager, err := Open(model.DB)
	require.NoError(t, err)
	if scenario == "extension" {
		legacy, e := manager.TraceDetail("prior-extension-upgrade")
		require.NoError(t, e)
		require.Len(t, legacy.Attempts, 2)
		require.Equal(t, "ABC", legacy.Attempts[0].Model)
		require.Equal(t, "abc", legacy.Attempts[1].Model)
		n, e := manager.BackfillAttempts(500)
		require.NoError(t, e)
		if previousHadAttemptIndex {
			require.Zero(t, n)
		} else {
			require.Equal(t, 1, n)
		}
		next, e := manager.TraceDetail(legacy.ID)
		require.NoError(t, e)
		require.Equal(t, legacy.Attempts, next.Attempts)
		require.NoError(t, model.DB.Where("trace_id = ?", legacy.ID).Delete(&AttemptRecord{}).Error)
		require.NoError(t, model.DB.Where("id = ?", legacy.ID).Delete(&Trace{}).Error)
	}
	verifyDiagnostics(t, manager)
	assertPresetOperations(t, manager)
	if engine == "mysql" {
		// Simulate an earlier enhanced installation that used MySQL TEXT.
		// The fixtures are still small here, so narrowing them cannot lose data.
		for _, column := range []struct{ table, name string }{
			{"line_manager_heads", "payload"}, {"line_manager_versions", "payload"},
			{"line_manager_states", "payload"}, {"line_manager_traces", "payload"},
			{"line_manager_incidents", "detail"},
		} {
			require.NoError(t, model.DB.Exec("ALTER TABLE "+column.table+" MODIFY COLUMN "+column.name+" TEXT").Error)
		}
		require.NoError(t, model.DB.Exec("ALTER TABLE line_manager_states CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci").Error)
		require.NoError(t, Migrate(model.DB))
		require.NoError(t, Migrate(model.DB))
		assertLargeTextColumns(t)
	}
	staleManager, err := Open(model.DB)
	require.NoError(t, err)
	Default = manager

	config := DefaultConfig()
	config.Routing.Lines = []routekit.Line{{ID: "matrix-line", Version: 1, Enabled: true, Budget: routekit.DefaultBudget(), Pools: []routekit.Pool{{Alias: "model-a", Mode: routekit.Sequential, Channels: []routekit.Channel{{ID: baseline.Channel.Id, Enabled: true, Weight: 1, ModelMode: routekit.Rotate, Models: []routekit.Model{{Name: "provider-model", Enabled: true}}}}}}}}
	config.Routing.Bindings.Global = "matrix-line"
	for i := range 2500 {
		config.Routing.Bindings.Groups[fmt.Sprintf("matrix-large-group-%04d", i)] = "matrix-line"
	}
	config.Health.MinSamples = 2
	config.Health.MaxSamples = 2000
	config.Notifications.Enabled = true
	config.Notifications.Recipients = []string{"fixture@example.invalid"}
	for _, invalidName := range []string{"provider-model ", " provider-model"} {
		invalidConfig := cloneConfig(config)
		invalidConfig.Routing.Lines[0].Pools[0].Channels[0].Models[0].Name = invalidName
		require.Error(t, invalidConfig.Validate(), "ambiguous padded model names must be rejected without trimming")
	}
	first, err := manager.Publish(0, config, baseline.User.Id, "initial fixture publish")
	require.NoError(t, err)
	require.EqualValues(t, 1, first.Revision)
	_, err = staleManager.Publish(0, config, baseline.User.Id, "stale writer")
	require.ErrorIs(t, err, ErrConflict, "the database CAS must reject another manager with a stale head")
	var head ConfigHead
	require.NoError(t, model.DB.First(&head, 1).Error)
	assert.EqualValues(t, 1, head.Revision)
	require.Greater(t, len(head.Payload), 65535, "valid routing configurations must exceed the old MySQL TEXT limit")

	// A history insert failure must roll back the head update atomically.
	require.NoError(t, model.DB.Create(&Version{ID: 2, Payload: "fault-injection fixture"}).Error)
	secondConfig := first.Config
	secondConfig.Quality.MinOutputTokens = 16
	_, err = manager.Publish(1, secondConfig, baseline.User.Id, "must roll back")
	require.Error(t, err)
	require.NoError(t, model.DB.First(&head, 1).Error)
	assert.EqualValues(t, 1, head.Revision)
	assert.EqualValues(t, 1, manager.Snapshot().Revision)
	require.NoError(t, model.DB.Delete(&Version{}, 2).Error)
	second, err := manager.Publish(1, secondConfig, baseline.User.Id, "changed threshold")
	require.NoError(t, err)
	require.EqualValues(t, 2, second.Revision)

	gin.SetMode(gin.TestMode)
	api := gin.New()
	api.Use(func(c *gin.Context) { c.Set("id", baseline.User.Id); c.Next() })
	Register(api.Group("/lines")) // Native authentication is covered separately.
	rollback := matrixHTTP(t, api, http.MethodPost, "/lines/rollback", map[string]any{"revision": 1, "expected_revision": 2, "note": "restore fixture"})
	require.Equal(t, http.StatusOK, rollback.Code, rollback.Body.String())
	rolled := manager.Snapshot()
	assert.EqualValues(t, 3, rolled.Revision)
	assert.Zero(t, rolled.Config.Quality.MinOutputTokens)
	conflict := matrixHTTP(t, api, http.MethodPost, "/lines/rollback", map[string]any{"revision": 1, "expected_revision": 2})
	assert.Equal(t, http.StatusConflict, conflict.Code)

	packet, text := int64(11), int64(22)
	trace := Trace{ID: "matrix-trace", CreatedAt: 1700000100, UserID: baseline.User.Id, TokenID: baseline.Token.Id, Alias: "model-a", LineID: "matrix-line", Revision: 3, Success: true, AttemptsCount: 2, FailuresCount: 1, FirstPacketMS: &packet, FirstTextMS: &text, CompleteMS: 190, InputTokens: 17, OutputTokens: 11, UsageSource: "upstream", Attempts: []Attempt{{Number: 1, ChannelID: baseline.Channel.Id, Model: "provider-model", Status: 503, Error: "fixture upstream unavailable", ElapsedMS: 50, Quality: "failure"}, {Number: 2, ChannelID: 10, Model: "provider-model", Success: true, Status: 200, ElapsedMS: 140, InputTokens: 17, OutputTokens: 11, UsageSource: "upstream", Quality: "success"}}}
	trace.Attempts[0].ErrorCode = "upstream_unavailable"
	require.NoError(t, manager.SaveTrace(trace))
	require.NoError(t, manager.SaveTrace(Trace{ID: "matrix-other-trace", CreatedAt: 1700000101, Alias: "model-b", LineID: "matrix-line", Success: false, AttemptsCount: 1, FailuresCount: 1, Error: "=SUM(1,2)", UsageSource: "unknown", Attempts: []Attempt{{Number: 1, ChannelID: 10, Model: "other", Status: 502, ErrorCode: "upstreamXunavailable"}}}))
	require.NoError(t, manager.SaveTrace(trace), "an identical final diagnostic can be replayed idempotently")
	conflicting := trace
	conflicting.Success = false
	require.Error(t, manager.SaveTrace(conflicting), "a different result must not overwrite an existing final trace")
	list := matrixHTTP(t, api, http.MethodGet, fmt.Sprintf("/lines/traces?alias=model-a&success=true&channel_id=%d", baseline.Channel.Id), nil)
	require.Equal(t, http.StatusOK, list.Code)
	var listed struct {
		Success bool `json:"success"`
		Data    struct {
			Items []Trace `json:"items"`
			Total int64   `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &listed))
	assert.True(t, listed.Success)
	require.EqualValues(t, 1, listed.Data.Total)
	require.Len(t, listed.Data.Items, 1)
	assert.Equal(t, trace.ID, listed.Data.Items[0].ID)
	detail := matrixHTTP(t, api, http.MethodGet, "/lines/traces/matrix-trace", nil)
	var detailed struct {
		Success bool  `json:"success"`
		Data    Trace `json:"data"`
	}
	require.NoError(t, common.Unmarshal(detail.Body.Bytes(), &detailed))
	assert.Equal(t, trace.Attempts, detailed.Data.Attempts)
	assert.Equal(t, &text, detailed.Data.FirstTextMS)
	assert.EqualValues(t, 11, detailed.Data.OutputTokens)
	for _, filter := range []struct {
		query  string
		wanted int64
	}{
		{fmt.Sprintf("user_id=%d&token_id=%d", baseline.User.Id, baseline.Token.Id), 1},
		{"user_id=999999", 0},
		{"token_id=999999", 0},
		{"start_time=1700000101", 1},
		{"end_time=1700000100", 1},
		{"start_time=1700000102", 0},
		{"error_code=upstream_unavailable", 1},
	} {
		response := matrixHTTP(t, api, http.MethodGet, "/lines/traces?"+filter.query, nil)
		require.Equal(t, http.StatusOK, response.Code, filter.query)
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &listed))
		assert.Equal(t, filter.wanted, listed.Data.Total, filter.query)
	}
	invalidFilter := matrixHTTP(t, api, http.MethodGet, "/lines/traces?start_time=invalid", nil)
	assert.Equal(t, http.StatusBadRequest, invalidFilter.Code)
	export := matrixHTTP(t, api, http.MethodGet, "/lines/traces/export?request_id=matrix-other-trace", nil)
	require.Equal(t, http.StatusOK, export.Code)
	assert.Contains(t, export.Header().Get("Content-Type"), "text/csv")
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(export.Body.String(), "\uFEFF"))).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "request_id", rows[0][0])
	assert.Equal(t, "matrix-other-trace", rows[1][0])
	assert.Empty(t, rows[1][11], "non-streaming first text stays not applicable")
	assert.Equal(t, "'=SUM(1,2)", rows[1][16], "CSV values must not become spreadsheet formulas")

	target := routekit.Target{ChannelID: baseline.Channel.Id, Model: "provider-model"}
	for _, requestID := range []string{"matrix-failure-one", "matrix-failure-two"} {
		epochs := manager.Epochs(target)
		manager.ObserveRequest(requestID, []Attempt{{Number: 1, ChannelID: target.ChannelID, Model: target.Model, Status: 503, Quality: string(healthkit.Failure)}}, epochs, manager.Snapshot().Config)
	}
	stateKey := fmt.Sprintf("model:%d:provider-model", baseline.Channel.Id)
	var disabled StateRecord
	require.NoError(t, model.DB.Where(map[string]any{"key": stateKey}).First(&disabled).Error)
	assert.Equal(t, string(healthkit.Disabled), disabled.Status)
	assert.Equal(t, 2, disabled.Samples)
	assert.Equal(t, 2, disabled.Failures)
	assert.False(t, manager.EligibleState(target))
	var pending int64
	require.NoError(t, model.DB.Model(&Incident{}).Where("delivery = ?", "pending").Count(&pending).Error)
	assert.Positive(t, pending, "health transitions must durably queue their alert in the same database")
	largeTrace, largeState, largeIncident := seedLargePayloads(t, manager, baseline.Channel.Id)
	// Restore normalizes nil recovery maps; capture the persisted checkpoint
	// after adding the independent large-state fixture.
	require.NoError(t, model.DB.Where(map[string]any{"key": stateKey}).First(&disabled).Error)

	for restart := range 2 {
		require.NoError(t, model.CloseDB())
		require.NoError(t, model.InitDB(), "native migration restart %d", restart+1)
		require.NoError(t, model.InitLogDB())
		manager, err = Open(model.DB)
		require.NoError(t, err)
		Default = manager
		assertNativeFixture(t, baseline)
		assert.EqualValues(t, 3, manager.Snapshot().Revision)
		assert.Equal(t, config.Routing.Bindings.Groups, manager.Snapshot().Config.Routing.Bindings.Groups)
		if engine == "mysql" {
			assertLargeTextColumns(t)
		}
		var retainedTrace Trace
		var retainedState StateRecord
		var retainedIncident Incident
		require.NoError(t, model.DB.First(&retainedTrace, "id = ?", largeTrace.ID).Error)
		require.NoError(t, model.DB.Where(map[string]any{"key": largeState.Key}).First(&retainedState).Error)
		require.NoError(t, model.DB.First(&retainedIncident, largeIncident.ID).Error)
		assert.Equal(t, largeTrace.Payload, retainedTrace.Payload)
		assert.Equal(t, largeState.Payload, retainedState.Payload)
		assert.Equal(t, largeIncident.Detail, retainedIncident.Detail)
		assertCaseSensitiveStates(t, manager, baseline.Channel.Id)
		largeDetail := matrixHTTP(t, api, http.MethodGet, "/lines/traces/"+largeTrace.ID, nil)
		require.Equal(t, http.StatusOK, largeDetail.Code)
		require.NoError(t, common.Unmarshal(largeDetail.Body.Bytes(), &detailed))
		assert.Equal(t, largeTrace.Attempts, detailed.Data.Attempts)
		var versionCount, headCount, traceCount int64
		require.NoError(t, model.DB.Model(&Version{}).Count(&versionCount).Error)
		require.NoError(t, model.DB.Model(&ConfigHead{}).Count(&headCount).Error)
		require.NoError(t, model.DB.Model(&Trace{}).Count(&traceCount).Error)
		assert.EqualValues(t, 3, versionCount)
		assert.EqualValues(t, 1, headCount)
		assert.EqualValues(t, 3, traceCount)
		var persisted StateRecord
		require.NoError(t, model.DB.Where(map[string]any{"key": stateKey}).First(&persisted).Error)
		if restart == 0 {
			assert.Equal(t, disabled.Payload, persisted.Payload)
			assert.False(t, manager.EligibleState(target))
			require.NoError(t, manager.Action(stateKey, "force", 0, "fixture force enable"))
			assert.True(t, manager.EligibleState(target))
		} else {
			assert.Equal(t, string(healthkit.Forced), persisted.Status)
			assert.Zero(t, persisted.ForceUntil, "indefinite force must survive restart")
			assert.True(t, manager.EligibleState(target))
		}
	}
	// Exercise the standalone producer, running snapshot, terminal update,
	// attempt index and health persistence against every actual dialect.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set(common.RequestIdKey, "matrix-async-relay")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, baseline.Token.Group)
	common.SetContextKey(c, constant.ContextKeyTokenId, baseline.Token.Id)
	common.SetContextKey(c, constant.ContextKeyUserId, baseline.User.Id)
	channel, err := Begin(c, "model-a", []string{baseline.Token.Group})
	require.NoError(t, err)
	require.NotNil(t, channel)
	request := RequestOf(c)
	require.NotNil(t, request)
	_, err = request.Next(c)
	require.NoError(t, err)
	progress := request.progressTrace(c)
	progress.Attempts = observedResult(progress.ID, request.Target, healthkit.Success).Attempts
	progress.Attempts[0].Phase = "running"
	progress.Attempts[0].Success = false
	require.NoError(t, request.saveProgress(progress))
	require.NoError(t, manager.FlushObservations(t.Context()))
	running, err := manager.TraceDetail(progress.ID)
	require.NoError(t, err)
	require.Equal(t, "running", running.Status)
	require.Len(t, running.Attempts, 1)
	require.Equal(t, "running", running.Attempts[0].Phase)
	request.Attempts = observedResult(progress.ID, request.Target, healthkit.Success).Attempts
	request.Finish(c)
	require.NoError(t, manager.FlushObservations(t.Context()))
	manager, err = Open(model.DB)
	require.NoError(t, err)
	Default = manager
	final, err := manager.TraceDetail(progress.ID)
	require.NoError(t, err)
	require.Equal(t, "success", final.Status)
	require.Equal(t, running.RegisteredNS, final.RegisteredNS)
	require.Positive(t, final.RegisteredNS)
	require.GreaterOrEqual(t, final.ClosedNS, final.RegisteredNS)
	require.Len(t, final.Attempts, 1)
	require.Equal(t, "completed", final.Attempts[0].Phase)
	observed := manager.engine.Snapshot(stateKey)
	require.Equal(t, healthkit.Forced, observed.Phase)
	require.Contains(t, observed.Seen, progress.ID)

	duplicateToken := baseline.Token
	duplicateToken.Id = 0
	require.Error(t, model.DB.Create(&duplicateToken).Error, "native token key uniqueness must survive migration")
	duplicateUser := baseline.User
	duplicateUser.Id = 0
	duplicateUser.AffCode = "another-ref"
	require.Error(t, model.DB.Create(&duplicateUser).Error, "native username uniqueness must survive migration")
	assertNativeFixture(t, baseline)
	// Exercise the documented export ceiling with one deterministic boundary
	// fixture, rather than inferring it from a SQL query or an implementation constant.
	exportBoundary := make([]Trace, 10001)
	for i := range exportBoundary {
		exportBoundary[i] = Trace{ID: fmt.Sprintf("csv-boundary-%05d", i), Alias: "csv-limit-fixture", CreatedAt: 1800000000 + int64(i), Payload: "[]"}
	}
	require.NoError(t, model.DB.CreateInBatches(&exportBoundary, 100).Error)
	boundedExport := matrixHTTP(t, api, http.MethodGet, "/lines/traces/export?alias=csv-limit-fixture", nil)
	require.Equal(t, http.StatusOK, boundedExport.Code)
	boundedRows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(boundedExport.Body.String(), "\uFEFF"))).ReadAll()
	require.NoError(t, err)
	require.Len(t, boundedRows, 10001, "10,000 data rows plus one header")
	assert.Equal(t, "csv-boundary-10000", boundedRows[1][0])
	assert.Equal(t, "csv-boundary-00001", boundedRows[len(boundedRows)-1][0])
	verifyNotificationDatabaseContract(t, manager)
	verifyHealthProbeDatabaseContract(t, manager)
	verifyAnalyticsDatabaseContract(t, manager)
	verifyAnalyticsNativeBillingContract(t, manager)
	verifyExtendedRetentionContract(t, manager)
	verifyExportDatabaseContract(t, manager)
	verifyCapacity(t, manager)
	verifyProbeCostDatabase(t, manager)
	verifyClusterNativeDatabase(t, manager)
	verifyAccessDatabase(t, manager)
	verifyClusterContracts(t, model.DB)
	t.Logf("PASS %s/%s: full native migrations + two restarts, native rows/indexes, CAS, atomic rollback, HTTP rollback, trace query, durable health/outbox, >64 KiB payloads (config=%d trace=%d state=%d incident=%d)", engine, scenario, len(head.Payload), len(largeTrace.Payload), len(largeState.Payload), len(largeIncident.Detail))
}

func assertLargeTextColumns(t *testing.T) {
	t.Helper()
	for _, column := range []struct{ table, name string }{
		{"line_manager_heads", "payload"}, {"line_manager_versions", "payload"},
		{"line_manager_states", "payload"}, {"line_manager_traces", "payload"},
		{"line_manager_incidents", "detail"},
	} {
		var dataType string
		require.NoError(t, model.DB.Raw("SELECT DATA_TYPE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ?", column.table, column.name).Scan(&dataType).Error)
		assert.Equal(t, "longtext", strings.ToLower(dataType), column.table+"."+column.name)
	}
	var collation string
	require.NoError(t, model.DB.Raw("SELECT TABLE_COLLATION FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?", "line_manager_states").Scan(&collation).Error)
	assert.Equal(t, "utf8mb4_bin", collation)
}

func assertCaseSensitiveStates(t *testing.T, manager *Manager, channelID int) {
	t.Helper()
	for _, fixture := range []struct {
		name     string
		phase    healthkit.Phase
		eligible bool
	}{{"ABC", healthkit.Disabled, false}, {"abc", healthkit.Available, true}} {
		var record StateRecord
		require.NoError(t, model.DB.Where(map[string]any{"key": fmt.Sprintf("model:%d:%s", channelID, fixture.name)}).First(&record).Error)
		assert.Equal(t, fixture.name, record.Model)
		assert.Equal(t, string(fixture.phase), record.Status)
		assert.Equal(t, fixture.eligible, manager.EligibleState(routekit.Target{ChannelID: channelID, Model: fixture.name}))
	}
}

func seedLargePayloads(t *testing.T, manager *Manager, channelID int) (Trace, StateRecord, Incident) {
	t.Helper()
	trace := Trace{ID: "matrix-large-trace", Alias: "large-payload-fixture", CreatedAt: 1700000102, AttemptsCount: 50, FailuresCount: 50}
	for i := range trace.AttemptsCount {
		trace.Attempts = append(trace.Attempts, Attempt{Number: i + 1, ChannelID: channelID, Model: "provider-model", Status: 503, Error: strings.Repeat("错误", 300), ErrorCode: "large_fixture", Quality: string(healthkit.Failure)})
	}
	require.NoError(t, manager.SaveTrace(trace))
	payload, err := common.Marshal(trace.Attempts)
	require.NoError(t, err)
	trace.Payload = LargeText(payload)
	require.Greater(t, len(trace.Payload), 65535)

	now := time.Now().UTC()
	state := healthkit.State{Key: fmt.Sprintf("model:%d:large-health-fixture", channelID), Rule: healthRule(manager.Snapshot().Config, manager.Snapshot().Revision), Epoch: 1, Phase: healthkit.Disabled, Since: now, UpdatedAt: now, Complete: true, Seen: map[string]time.Time{}}
	for i := range 1000 {
		id := fmt.Sprintf("matrix-large-health-request-%04d", i)
		state.Samples = append(state.Samples, healthkit.Sample{RequestID: id, Epoch: 1, At: now, Outcome: healthkit.Failure})
		state.Seen[id] = now
	}
	state.Failures = len(state.Samples)
	states := append(manager.engine.SnapshotAll(), state)
	for _, fixture := range []struct {
		name  string
		phase healthkit.Phase
	}{{"ABC", healthkit.Disabled}, {"abc", healthkit.Available}} {
		states = append(states, healthkit.State{Key: fmt.Sprintf("model:%d:%s", channelID, fixture.name), Rule: state.Rule, Epoch: 1, Phase: fixture.phase, Since: now, UpdatedAt: now, Complete: true})
	}
	require.NoError(t, manager.engine.Restore(states))
	manager.mu.Lock()
	err = manager.persistHealthLocked(manager.engine.SnapshotAll(), nil, "", "")
	manager.mu.Unlock()
	require.NoError(t, err)
	assertCaseSensitiveStates(t, manager, channelID)
	var record StateRecord
	require.NoError(t, model.DB.Where(map[string]any{"key": state.Key}).First(&record).Error)
	require.Greater(t, len(record.Payload), 65535)

	detail, err := common.Marshal(map[string]any{"message": strings.Repeat("完整的多模型线路影响说明。", 3000), "fixture": true})
	require.NoError(t, err)
	incident := Incident{Kind: "large_fixture", Key: state.Key, Detail: LargeText(detail), Delivery: "disabled", Recipients: "[]"}
	require.Greater(t, len(incident.Detail), 65535)
	require.NoError(t, model.DB.Create(&incident).Error)
	return trace, record, incident
}

func matrixHTTP(t *testing.T, handler http.Handler, method, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if payload != nil {
		var err error
		data, err = common.Marshal(payload)
		require.NoError(t, err)
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(data))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func seedNativeFixture(t *testing.T) nativeBaseline {
	t.Helper()
	baseURL := "https://upstream.invalid"
	base := nativeBaseline{Source: "fresh fork", Indexes: map[string][]nativeIndexSnapshot{}}
	base.User = model.User{Username: "matrix-user", Password: "unusable-fixture-hash", DisplayName: "迁移保留用户", Email: "fixture@example.invalid", Role: 1, Status: 1, Quota: 12000000000, UsedQuota: 97, RequestCount: 3, Group: "matrix", AffCode: "matrix-ref", AuthVersion: 1, CreatedAt: 1700000000}
	require.NoError(t, model.DB.Create(&base.User).Error)
	base.Channel = model.Channel{Type: 1, Key: "fixture-channel-key-not-real", Name: "迁移保留渠道", Status: 1, Models: "provider-model", Group: "matrix", BaseURL: &baseURL, UsedQuota: 97, ChannelInfo: model.ChannelInfo{MultiKeyStatusList: map[int]int{0: 1}}}
	require.NoError(t, model.DB.Create(&base.Channel).Error)
	base.Token = model.Token{UserId: base.User.Id, Key: "matrix-token-fixture-not-a-real-access-token", Name: "迁移保留令牌", Status: 1, RemainQuota: 5000, UsedQuota: 97, ModelLimitsEnabled: true, ModelLimits: "model-a", Group: "matrix", CreatedTime: 1700000000, ExpiredTime: -1}
	require.NoError(t, model.DB.Create(&base.Token).Error)
	base.Log = model.Log{UserId: base.User.Id, Username: base.User.Username, TokenId: base.Token.Id, TokenName: base.Token.Name, ChannelId: base.Channel.Id, ModelName: "model-a", CreatedAt: 1700000001, Type: model.LogTypeConsume, Content: "migration fixture", Quota: 97, PromptTokens: 17, CompletionTokens: 11, Group: "matrix", RequestId: "matrix-native-request"}
	require.NoError(t, model.LOG_DB.Create(&base.Log).Error)
	for _, database := range []struct {
		name string
		db   *gorm.DB
	}{{"main", model.DB}, {"log", model.LOG_DB}} {
		tables, err := database.db.Migrator().GetTables()
		require.NoError(t, err)
		for _, table := range tables {
			if table != "sqlite_sequence" {
				base.Indexes[database.name+":"+table] = readNativeIndexes(t, database.db, table)
			}
		}
	}
	return base
}

func readNativeIndexes(t *testing.T, db *gorm.DB, table string) []nativeIndexSnapshot {
	t.Helper()
	indexes, err := db.Session(&gorm.Session{Logger: logger.Discard}).Migrator().GetIndexes(table)
	require.NoError(t, err)
	rows := make([]nativeIndexSnapshot, 0, len(indexes))
	for _, index := range indexes {
		unique, _ := index.Unique()
		primary, _ := index.PrimaryKey()
		rows = append(rows, nativeIndexSnapshot{Name: index.Name(), Columns: index.Columns(), Unique: unique, Primary: primary})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}

func assertNativeFixture(t *testing.T, baseline nativeBaseline) {
	t.Helper()
	var user model.User
	var channel model.Channel
	var token model.Token
	var nativeLog model.Log
	require.NoError(t, model.DB.First(&user, baseline.User.Id).Error)
	require.NoError(t, model.DB.First(&channel, baseline.Channel.Id).Error)
	require.NoError(t, model.DB.First(&token, baseline.Token.Id).Error)
	require.NoError(t, model.LOG_DB.First(&nativeLog, baseline.Log.Id).Error)
	assert.Equal(t, baseline.User.Username, user.Username)
	assert.Equal(t, baseline.User.DisplayName, user.DisplayName)
	assert.Equal(t, baseline.User.Quota, user.Quota)
	assert.Equal(t, baseline.User.UsedQuota, user.UsedQuota)
	assert.Equal(t, baseline.User.RequestCount, user.RequestCount)
	assert.EqualValues(t, 1, user.AuthVersion)
	assert.Equal(t, baseline.Channel.Name, channel.Name)
	assert.Equal(t, baseline.Channel.Key, channel.Key)
	assert.Equal(t, baseline.Channel.Models, channel.Models)
	assert.Equal(t, baseline.Channel.Status, channel.Status)
	assert.Equal(t, baseline.Channel.ChannelInfo, channel.ChannelInfo)
	assert.Equal(t, baseline.Token.Key, token.Key)
	assert.Equal(t, baseline.Token.ModelLimits, token.ModelLimits)
	assert.Equal(t, baseline.Token.RemainQuota, token.RemainQuota)
	assert.Equal(t, baseline.Token.UsedQuota, token.UsedQuota)
	assert.Equal(t, baseline.Log.RequestId, nativeLog.RequestId)
	assert.Equal(t, baseline.Log.Quota, nativeLog.Quota)
	assert.Equal(t, baseline.Log.PromptTokens, nativeLog.PromptTokens)
	assert.Equal(t, baseline.Log.CompletionTokens, nativeLog.CompletionTokens)
	for identity, expected := range baseline.Indexes {
		kind, table, _ := strings.Cut(identity, ":")
		db := model.DB
		if kind == "log" {
			db = model.LOG_DB
		}
		require.True(t, db.Migrator().HasTable(table), "native table %s", identity)
		assert.Equal(t, expected, readNativeIndexes(t, db, table), "native indexes %s", identity)
	}
}
