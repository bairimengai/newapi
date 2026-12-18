package linemanager

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/routekit"
)

type connectInput struct {
	JoinExisting bool     `json:"join_existing"`
	BaseURL      string   `json:"base_url"`
	Key          string   `json:"key"`
	Group        string   `json:"group"`
	Alias        string   `json:"alias"`
	Models       []string `json:"models"`
	RequestID    string   `json:"request_id"`
	Price        *float64 `json:"price"`
}
type connectResult struct {
	ChannelID int    `json:"channel_id"`
	TokenID   int    `json:"token_id"`
	Group     string `json:"group"`
	Model     string `json:"model"`
}

var connectID = regexp.MustCompile("^[a-zA-Z0-9_-]{8,64}$")
var groupID = regexp.MustCompile("^[a-zA-Z0-9_.-]{1,48}$")

func (in *connectInput) validate() error {
	u, e := url.Parse(in.BaseURL)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(in.BaseURL) > 191 {
		return errors.New("Invalid upstream base URL")
	}
	in.BaseURL = strings.TrimRight(in.BaseURL, "/")
	if (!in.JoinExisting && !groupID.MatchString(in.Group)) || strings.TrimSpace(in.Group) == "" || strings.ContainsAny(in.Group, ",\r\n") || in.Group == "auto" || !connectID.MatchString(in.RequestID) || len(in.Models) == 0 || len(in.Models) > 32 || strings.TrimSpace(in.Key) == "" || strings.ContainsAny(in.Key, "\r\n") {
		return errors.New("Invalid quick connection parameters")
	}
	for _, n := range append(slices.Clone(in.Models), in.Alias) {
		if n == "" || strings.TrimSpace(n) != n || len(n) > 200 || strings.ContainsAny(n, ",\r\n") {
			return errors.New("Invalid model name")
		}
	}
	if in.Price != nil && (*in.Price < 0 || *in.Price > 10000) {
		return errors.New("Invalid per-request price")
	}
	return nil
}

// Lock each option before extending its JSON object so concurrent additions survive.
func addConnectOption[T any](tx *gorm.DB, key, name string, value T, defaults string) error {
	row := model.Option{Key: key, Value: defaults}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(&model.Option{Key: key}).First(&row).Error; err != nil {
		return err
	}
	values := map[string]T{}
	if err := common.UnmarshalJsonStr(row.Value, &values); err != nil {
		return err
	}
	if _, ok := values[name]; ok {
		return errors.New("Name already in use")
	}
	values[name] = value
	raw, err := common.Marshal(values)
	if err != nil {
		return err
	}
	return tx.Model(&row).Update("value", string(raw)).Error
}

func QuickConnect(c *gin.Context) {
	var in connectInput
	if e := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10), &in); e != nil {
		fail(c, errors.New("Invalid quick connection parameters"))
		return
	}
	if e := in.validate(); e != nil {
		fail(c, e)
		return
	}
	m := Default
	if m == nil {
		fail(c, errors.New("Line manager unavailable"))
		return
	}
	actor := c.GetInt("id")
	if in.JoinExisting {
		userGroup, err := model.GetUserGroup(actor, true)
		if err != nil || !service.IsUserSelectableGroup(userGroup, in.Group) {
			fail(c, errors.New("Selected group is unavailable"))
			return
		}
	}
	m.healthChanges.Lock()
	m.mu.Lock()
	result, e := m.createConnection(in, actor)
	m.mu.Unlock()
	m.healthChanges.Unlock()
	if e != nil {
		fail(c, e)
		return
	}
	model.BumpSyncTopic(model.SyncTopicChannels)
	model.BumpSyncTopic(model.SyncTopicOptions)
	if e = model.LoadOptionsFromDatabase(); e != nil {
		fail(c, errors.New("Configuration saved; retry to reload options"))
		return
	}
	model.InitChannelCache()
	model.InvalidatePricingCache()
	ok(c, result)
}

func (m *Manager) createConnection(in connectInput, actor int) (connectResult, error) {
	result := connectResult{Group: in.Group, Model: in.Alias}
	marker := fmt.Sprintf("quick-connect/%d/%s", actor, in.RequestID)
	tokenName := "quick-" + in.RequestID
	channelName := in.Group
	if in.JoinExisting {
		channelName = "quick-" + in.RequestID
	}
	var committed *Snapshot
	err := m.db.Transaction(func(tx *gorm.DB) error {
		var head ConfigHead
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&head, 1).Error; err != nil {
			return err
		}
		var cfg Config
		if err := common.UnmarshalJsonStr(string(head.Payload), &cfg); err != nil {
			return err
		}
		var existing []model.Channel
		if err := tx.Select("id", "remark").Where("name = ?", channelName).Find(&existing).Error; err != nil {
			return err
		}
		if len(existing) > 0 {
			if len(existing) != 1 || existing[0].Remark == nil || *existing[0].Remark != marker {
				return errors.New("Group or channel already exists")
			}
			var token model.Token
			if err := tx.Where(&model.Token{UserId: actor, Name: tokenName, Group: in.Group}).First(&token).Error; err != nil {
				return err
			}
			if token.ModelLimits != in.Alias {
				return errors.New("Connection already created with another model")
			}
			result.TokenID = token.Id
			result.ChannelID = existing[0].Id
			return nil
		}
		if slices.Contains(in.Models, in.Alias) {
			return errNameConflict
		}
		names := aliasCounts(cfg.Routing)
		if names[in.Alias] > 0 {
			return errNameConflict
		}
		for _, name := range in.Models {
			if names[name] > 0 {
				return errNameConflict
			}
		}
		var occupied int64
		if err := tx.Model(&model.Ability{}).Where("model = ?", in.Alias).Count(&occupied).Error; err != nil {
			return err
		}
		if occupied > 0 {
			return errNameConflict
		}
		bound := cfg.Routing.Bindings.Groups[in.Group]
		if bound == "" {
			bound = cfg.Routing.Bindings.Global
		}
		var targetLine *routekit.Line
		if in.JoinExisting {
			for i := range cfg.Routing.Lines {
				if cfg.Routing.Lines[i].ID == bound {
					targetLine = &cfg.Routing.Lines[i]
					break
				}
			}
			if bound != "" && (targetLine == nil || !targetLine.Enabled) {
				return errors.New("Selected group line is unavailable")
			}
		} else {
			for _, l := range cfg.Routing.Lines {
				if l.ID == in.Group {
					return errors.New("Line already exists")
				}
			}
			if _, found := cfg.Routing.Bindings.Groups[in.Group]; found {
				return errors.New("Group binding already exists")
			}
			if err := addConnectOption(tx, "GroupRatio", in.Group, 1.0, ratio_setting.GroupRatio2JSONString()); err != nil {
				return err
			}
			if err := addConnectOption(tx, "UserUsableGroups", in.Group, in.Group, setting.UserUsableGroups2JSONString()); err != nil {
				return err
			}
		}
		_, _, priced := ratio_setting.GetModelRatioOrPrice(in.Alias)
		if !priced && billing_setting.GetBillingMode(in.Alias) != billing_setting.BillingModeTieredExpr {
			if in.Price == nil {
				return errors.New("QUICK_CONNECT_PRICE_REQUIRED")
			}
			if err := addConnectOption(tx, "ModelPrice", in.Alias, *in.Price, ratio_setting.ModelPrice2JSONString()); err != nil {
				return err
			}
		}
		now := time.Now().Unix()
		weight := uint(1)
		ch := model.Channel{Name: channelName, Group: in.Group, Type: 1, Status: 1, BaseURL: &in.BaseURL, Key: in.Key, Models: strings.Join(in.Models, ","), TestModel: &in.Models[0], Weight: &weight, CreatedTime: now, Remark: &marker}
		if err := tx.Create(&ch).Error; err != nil {
			return errors.New("Could not create channel")
		}
		if err := ch.AddAbilities(tx); err != nil {
			return err
		}
		candidates := make([]routekit.Model, 0, len(in.Models))
		for i, n := range in.Models {
			candidates = append(candidates, routekit.Model{Name: n, Enabled: true, Position: i + 1})
		}
		channel := routekit.Channel{ID: ch.Id, Enabled: true, Weight: 1, ModelMode: "priority", Models: candidates}
		pool := routekit.Pool{Alias: in.Alias, Mode: "model_priority", Channels: []routekit.Channel{channel}}
		rev := head.Revision + 1
		lineID := in.Group
		if targetLine != nil {
			targetLine.Pools = append(targetLine.Pools, pool)
			targetLine.Version = max(rev, targetLine.Version+1)
		} else {
			if in.JoinExisting {
				lineID = channelName
			}
			for _, l := range cfg.Routing.Lines {
				if l.ID == lineID {
					return errors.New("Line already exists")
				}
			}
			cfg.Routing.Lines = append(cfg.Routing.Lines, routekit.Line{ID: lineID, Enabled: true, Version: rev, Budget: routekit.DefaultBudget(), Pools: []routekit.Pool{pool}})
			if !in.JoinExisting {
				if cfg.Routing.Bindings.Groups == nil {
					cfg.Routing.Bindings.Groups = map[string]string{}
				}
				cfg.Routing.Bindings.Groups[in.Group] = lineID
			}
		}
		var count int64
		if err := tx.Model(&model.Token{}).Where("user_id = ?", actor).Count(&count).Error; err != nil {
			return err
		}
		if count >= int64(operation_setting.GetMaxUserTokens()) {
			return errors.New("Maximum number of tokens reached")
		}
		key, err := common.GenerateKey()
		if err != nil {
			return err
		}
		token := model.Token{UserId: actor, Name: tokenName, Key: key, Group: in.Group, Status: common.TokenStatusEnabled, ModelLimitsEnabled: true, ModelLimits: in.Alias, CreatedTime: now, AccessedTime: now, ExpiredTime: -1, UnlimitedQuota: true}
		if err = tx.Create(&token).Error; err != nil {
			return errors.New("Could not create dedicated token")
		}
		if in.JoinExisting && bound == "" {
			if cfg.Routing.Bindings.Tokens == nil {
				cfg.Routing.Bindings.Tokens = map[string]string{}
			}
			cfg.Routing.Bindings.Tokens[fmt.Sprint(token.Id)] = lineID
		}
		cfg.normalizeModelHealth()
		if err := cfg.Validate(); err != nil {
			return err
		}
		raw, err := common.Marshal(cfg)
		if err != nil {
			return err
		}
		if err = tx.Model(&head).Updates(map[string]any{"revision": rev, "payload": string(raw)}).Error; err != nil {
			return err
		}
		if err = tx.Create(&Version{ID: rev, ActorID: actor, CreatedAt: now, Note: "Quick connect: " + in.Group, Payload: LargeText(raw)}).Error; err != nil {
			return err
		}
		result.TokenID = token.Id
		result.ChannelID = ch.Id
		committed = &Snapshot{Revision: rev, Config: cfg}
		return nil
	})
	if err == nil && committed != nil {
		if err = m.router.Publish(committed.Config.Routing); err != nil {
			return result, err
		}
		m.snapshot = *committed
		m.modelLimits = physicalLimits(committed.Config)
	}
	return result, err
}
