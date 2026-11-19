package linemanager

import (
	"crypto/subtle"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var ErrAccessRevoked = errors.New("request authorization is no longer valid")
var ErrAccessVerificationUnavailable = errors.New("request authorization verification is temporarily unavailable")

func accessReadError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrAccessRevoked
	}
	// Database diagnostics never contain a token/key in the public error.
	return ErrAccessVerificationUnavailable
}

// RevalidateAccess is called after queue admission and before EVERY dispatch.
// Do not use authentication caches here: revocation must apply to subsequent
// attempts of an already admitted request. Billing remains with the native
// pre-consume/settlement flow; checking the remaining balance again would reject
// a request because of its own reservation.
func (r *Request) RevalidateAccess(c *gin.Context) error {
	userID := c.GetInt("id")
	if userID <= 0 {
		return ErrAccessRevoked
	}
	if model.DB == nil {
		return ErrAccessVerificationUnavailable
	}
	db := model.DB.WithContext(r.context)
	var user model.User
	if err := db.Select([]string{"id", "status", "group", "auth_version"}).First(&user, userID).Error; err != nil {
		return accessReadError(err)
	}
	if user.Status != common.UserStatusEnabled || user.Group != common.GetContextKeyString(c, constant.ContextKeyUserGroup) {
		return ErrAccessRevoked
	}
	tokenID := common.GetContextKeyInt(c, constant.ContextKeyTokenId)
	if tokenID <= 0 {
		// The playground uses a native dashboard session, not an API token.
		if c.Request.URL.Path != "/pg/chat/completions" || c.GetBool("use_access_token") {
			return ErrAccessRevoked
		}
		var session model.UserSession
		if err := db.First(&session, "sid = ?", c.GetString("session_id")).Error; err != nil {
			return accessReadError(err)
		}
		if session.UserID != userID || session.Status != model.UserSessionStatusActive || session.RevokedAt != 0 || session.ExpiresAt <= time.Now().Unix() || session.Version != c.GetInt64("session_version") || session.UserAuthVersion != user.AuthVersion || user.AuthVersion != c.GetInt64("auth_version") {
			return ErrAccessRevoked
		}
		if !service.IsUserSelectableGroup(user.Group, r.Group) {
			return ErrAccessRevoked
		}
		return nil
	}
	var token model.Token
	if err := db.First(&token, tokenID).Error; err != nil {
		return accessReadError(err)
	}
	key := common.GetContextKeyString(c, constant.ContextKeyTokenKey)
	if token.UserId != userID || key == "" || subtle.ConstantTimeCompare([]byte(token.Key), []byte(key)) != 1 || (token.Status != common.TokenStatusEnabled && token.Status != common.TokenStatusExhausted) || (token.ExpiredTime != -1 && token.ExpiredTime <= time.Now().Unix()) {
		return ErrAccessRevoked
	}
	// Exhaustion can be caused by this request's native reservation; explicit
	// disable/expiry, ownership and credential changes must still stop dispatch.
	if token.ModelLimitsEnabled {
		limits := token.GetModelLimitsMap()
		if !limits[r.Alias] && !limits[ratio_setting.FormatMatchingModelName(r.Alias)] && !limits[ratio_setting.RoutingMatchModelName(r.Alias)] {
			return ErrAccessRevoked
		}
	}
	if ips := token.GetIpLimits(); len(ips) != 0 {
		ip := net.ParseIP(c.ClientIP())
		if ip == nil || !common.IsIpInCIDRList(ip, ips) {
			return ErrAccessRevoked
		}
	}
	if token.Group != common.GetContextKeyString(c, constant.ContextKeyTokenGroup) {
		return ErrAccessRevoked
	}
	if token.Group == "auto" {
		if !service.GroupInUserUsableGroups(user.Group, "auto") {
			return ErrAccessRevoked
		}
		groups := service.GetUserAutoGroup(user.Group)
		if strings.TrimSpace(token.AutoGroups) != "" {
			allowed, err := token.GetAutoGroups()
			if err != nil {
				return ErrAccessRevoked
			}
			groups = service.FilterUserTokenAutoGroups(user.Group, allowed)
		}
		if !slices.Contains(groups, r.Group) {
			return ErrAccessRevoked
		}
		return nil
	}
	group := token.Group
	if group == "" {
		group = user.Group
	}
	if c.Request.URL.Path == "/pg/chat/completions" {
		if !service.IsUserSelectableGroup(group, r.Group) {
			return ErrAccessRevoked
		}
	} else if group != r.Group || !service.IsUserSelectableGroup(user.Group, r.Group) {
		return ErrAccessRevoked
	}
	return nil
}
