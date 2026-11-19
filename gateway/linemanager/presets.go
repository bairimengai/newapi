package linemanager

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/routekit"
)

// Presets are immutable routing snapshots. They never contain native channels,
// credentials, health states or prices. Restoration uses the existing draft /
// preview / revision-checked publish path, not a second configuration writer.
type LinePreset struct {
	ID             int64     `gorm:"primaryKey" json:"id"`
	OwnerID        int       `gorm:"uniqueIndex:idx_line_preset_request;index" json:"owner_id"`
	ClientID       string    `gorm:"size:100;uniqueIndex:idx_line_preset_request" json:"-"`
	Name           string    `gorm:"size:120" json:"name"`
	Description    string    `gorm:"type:text" json:"description"`
	Visibility     string    `gorm:"size:20;index" json:"visibility"`
	SchemaVersion  int       `json:"schema_version"`
	SourceRevision int64     `json:"source_revision"`
	CreatedAt      int64     `json:"created_at"`
	Payload        LargeText `json:"-"`
	Favorite       bool      `gorm:"-" json:"favorite"`
	CanDelete      bool      `gorm:"-" json:"can_delete"`
}

func (LinePreset) TableName() string { return "line_manager_presets" }

type LinePresetFavorite struct {
	OwnerID  int         `gorm:"primaryKey"`
	PresetID int64       `gorm:"primaryKey"`
	Preset   *LinePreset `gorm:"foreignKey:PresetID;constraint:OnDelete:CASCADE"`
}

func (LinePresetFavorite) TableName() string { return "line_manager_preset_favorites" }

func presetModels() []any { return []any{&LinePreset{}, &LinePresetFavorite{}} }

type presetInput struct {
	ClientID       string          `json:"client_id"`
	Name           string          `json:"name"`
	Description    string          `json:"description"`
	Visibility     string          `json:"visibility"`
	SourceRevision int64           `json:"source_revision"`
	Routing        routekit.Config `json:"routing"`
}

func visiblePreset(db *gorm.DB, actor int, id int64) *gorm.DB {
	return db.Where("id = ? AND (owner_id = ? OR visibility = ?)", id, actor, "admins")
}

// RegisterPresets must receive the same AdminAuth + cookie-origin-guarded group
// as Register. Owner filtering is also enforced here, never only in the UI.
func RegisterPresets(group *gin.RouterGroup) {
	presets := group.Group("/presets")
	presets.Use(func(c *gin.Context) {
		if Default == nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Line manager is unavailable"})
			return
		}
		if c.GetInt("id") <= 0 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": "Authentication required"})
			return
		}
		c.Next()
	})
	presets.GET("", func(c *gin.Context) {
		actor := c.GetInt("id")
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		page = max(1, min(page, 10000))
		query := Default.db.Model(&LinePreset{}).Where("owner_id = ? OR visibility = ?", actor, "admins")
		var total int64
		if err := query.Count(&total).Error; err != nil {
			fail(c, err)
			return
		}
		items := []LinePreset{}
		if err := query.Omit("payload").Order("id DESC").Limit(50).Offset((page - 1) * 50).Find(&items).Error; err != nil {
			fail(c, err)
			return
		}
		ids := make([]int64, 0, len(items))
		for _, item := range items {
			ids = append(ids, item.ID)
		}
		favorites := []LinePresetFavorite{}
		if len(ids) > 0 {
			if err := Default.db.Where("owner_id = ? AND preset_id IN ?", actor, ids).Find(&favorites).Error; err != nil {
				fail(c, err)
				return
			}
		}
		favoriteIDs := map[int64]bool{}
		for _, favorite := range favorites {
			favoriteIDs[favorite.PresetID] = true
		}
		for i := range items {
			items[i].Favorite = favoriteIDs[items[i].ID]
			items[i].CanDelete = items[i].OwnerID == actor
		}
		ok(c, gin.H{"items": items, "total": total})
	})
	presets.POST("", func(c *gin.Context) {
		var input presetInput
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20), &input); err != nil {
			fail(c, err)
			return
		}
		input.Name = strings.TrimSpace(input.Name)
		if input.Name == "" || len(input.Name) > 120 || len(input.Description) > 2000 || input.ClientID == "" || len(input.ClientID) > 100 || input.SourceRevision < 0 {
			fail(c, errors.New("Preset name, description or request identifier is invalid"))
			return
		}
		if input.Visibility != "private" && input.Visibility != "admins" {
			fail(c, errors.New("Invalid preset visibility"))
			return
		}
		config := DefaultConfig()
		config.Routing = input.Routing
		if err := config.Validate(); err != nil {
			fail(c, err)
			return
		}
		payload, err := common.Marshal(input.Routing)
		if err != nil {
			fail(c, err)
			return
		}
		preset := LinePreset{OwnerID: c.GetInt("id"), ClientID: input.ClientID, Name: input.Name, Description: input.Description, Visibility: input.Visibility, SourceRevision: input.SourceRevision, SchemaVersion: 1, CreatedAt: time.Now().Unix(), Payload: LargeText(payload)}
		// A repeated request returns the first immutable snapshot; retries cannot
		// create duplicates or overwrite it with a different body.
		if err := Default.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&preset).Error; err != nil {
			fail(c, err)
			return
		}
		if err := Default.db.Where("owner_id = ? AND client_id = ?", preset.OwnerID, input.ClientID).First(&preset).Error; err != nil {
			fail(c, err)
			return
		}
		preset.CanDelete = true
		ok(c, preset)
	})
	presets.GET("/:id", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			fail(c, errors.New("Invalid preset identifier"))
			return
		}
		var preset LinePreset
		if err := visiblePreset(Default.db, c.GetInt("id"), id).First(&preset).Error; err != nil {
			presetFailure(c, err)
			return
		}
		var routing routekit.Config
		if err := common.UnmarshalJsonStr(string(preset.Payload), &routing); err != nil {
			fail(c, err)
			return
		}
		preset.CanDelete = preset.OwnerID == c.GetInt("id")
		ok(c, gin.H{"preset": preset, "routing": routing})
	})
	presets.PUT("/:id/favorite", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			fail(c, errors.New("Invalid preset identifier"))
			return
		}
		var input struct {
			Favorite bool `json:"favorite"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 1024), &input); err != nil {
			fail(c, err)
			return
		}
		actor := c.GetInt("id")
		err = Default.db.Transaction(func(tx *gorm.DB) error {
			var preset LinePreset
			if err := visiblePreset(tx, actor, id).First(&preset).Error; err != nil {
				return err
			}
			favorite := LinePresetFavorite{OwnerID: actor, PresetID: id}
			if input.Favorite {
				return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&favorite).Error
			}
			return tx.Where("owner_id = ? AND preset_id = ?", actor, id).Delete(&LinePresetFavorite{}).Error
		})
		if err != nil {
			presetFailure(c, err)
			return
		}
		ok(c, gin.H{"favorite": input.Favorite})
	})
	presets.DELETE("/:id", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			fail(c, errors.New("Invalid preset identifier"))
			return
		}
		err = Default.db.Transaction(func(tx *gorm.DB) error {
			var preset LinePreset
			if err := tx.Where("id = ? AND owner_id = ?", id, c.GetInt("id")).First(&preset).Error; err != nil {
				return err
			}
			if err := tx.Where("preset_id = ?", id).Delete(&LinePresetFavorite{}).Error; err != nil {
				return err
			}
			return tx.Delete(&preset).Error
		})
		if err != nil {
			presetFailure(c, err)
			return
		}
		ok(c, gin.H{"deleted": true})
	})
}

func presetFailure(c *gin.Context, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Preset not found or inaccessible"})
		return
	}
	fail(c, err)
}
