//go:build ignore

// Compile this file from an independently verified upstream module directory.
// It exercises that release's real startup migrations, not copied table models.
package main

import (
	"fmt"
	"os"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type indexSnapshot struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Unique  bool     `json:"unique"`
	Primary bool     `json:"primary"`
}

type baseline struct {
	Source  string                     `json:"source"`
	User    model.User                 `json:"user"`
	Channel model.Channel              `json:"channel"`
	Token   model.Token                `json:"token"`
	Log     model.Log                  `json:"log"`
	Indexes map[string][]indexSnapshot `json:"indexes"`
}

func main() {
	if os.Getenv("NEWAPI_MATRIX_ALLOW") != "isolated-fixtures" {
		panic("explicit isolated fixture environment required")
	}
	common.IsMasterNode = true
	if path := os.Getenv("SQLITE_PATH"); path != "" {
		common.SQLitePath = path
	}
	must(model.InitDB())
	must(model.InitLogDB())
	defer model.CloseDB()
	baseURL := "https://upstream.invalid"
	fixture := baseline{Source: "official v1.0.0-rc.51 model.InitDB + model.InitLogDB", Indexes: map[string][]indexSnapshot{}}
	fixture.User = model.User{Username: "matrix-user", Password: "unusable-fixture-hash", DisplayName: "迁移保留用户", Email: "fixture@example.invalid", Role: 1, Status: 1, Quota: 12000000000, UsedQuota: 97, RequestCount: 3, Group: "matrix", AffCode: "matrix-ref", AuthVersion: 1, CreatedAt: 1700000000}
	must(model.DB.Create(&fixture.User).Error)
	fixture.Channel = model.Channel{Type: 1, Key: "fixture-channel-key-not-real", Name: "迁移保留渠道", Status: 1, Models: "provider-model", Group: "matrix", BaseURL: &baseURL, UsedQuota: 97, ChannelInfo: model.ChannelInfo{MultiKeyStatusList: map[int]int{0: 1}}}
	must(model.DB.Create(&fixture.Channel).Error)
	fixture.Token = model.Token{UserId: fixture.User.Id, Key: "matrix-token-fixture-not-a-real-access-token", Name: "迁移保留令牌", Status: 1, RemainQuota: 5000, UsedQuota: 97, ModelLimitsEnabled: true, ModelLimits: "model-a", Group: "matrix", CreatedTime: 1700000000, ExpiredTime: -1}
	must(model.DB.Create(&fixture.Token).Error)
	fixture.Log = model.Log{UserId: fixture.User.Id, Username: fixture.User.Username, TokenId: fixture.Token.Id, TokenName: fixture.Token.Name, ChannelId: fixture.Channel.Id, ModelName: "model-a", CreatedAt: 1700000001, Type: model.LogTypeConsume, Content: "migration fixture", Quota: 97, PromptTokens: 17, CompletionTokens: 11, Group: "matrix", RequestId: "matrix-native-request"}
	must(model.LOG_DB.Create(&fixture.Log).Error)
	for _, database := range []struct {
		name string
		db   *gorm.DB
	}{{"main", model.DB}, {"log", model.LOG_DB}} {
		tables, err := database.db.Migrator().GetTables()
		must(err)
		for _, table := range tables {
			if table == "sqlite_sequence" {
				continue
			}
			indexes, err := database.db.Session(&gorm.Session{Logger: logger.Discard}).Migrator().GetIndexes(table)
			must(err)
			rows := make([]indexSnapshot, 0, len(indexes))
			for _, index := range indexes {
				unique, _ := index.Unique()
				primary, _ := index.PrimaryKey()
				rows = append(rows, indexSnapshot{Name: index.Name(), Columns: index.Columns(), Unique: unique, Primary: primary})
			}
			sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
			fixture.Indexes[database.name+":"+table] = rows
		}
	}
	data, err := common.Marshal(fixture)
	must(err)
	must(os.WriteFile(os.Getenv("NEWAPI_MATRIX_BASELINE"), data, 0600))
	fmt.Println("Official rc.51 migration and representative fixture seed completed.")
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
