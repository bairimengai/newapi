package linemanager

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/healthkit"
)

// The independent native-sync lease avoids recursively acquiring the health
// lease when the caller just committed a health transition. Locking the shared
// state row in the SAME transaction as the native CAS fences newer transitions.
func (m *Manager) syncClusterNativeHealth(state healthkit.State, allowManualEnable bool) error {
	id, name, err := parseHealthKey(state.Key)
	if err != nil || name != "" || state.Phase == healthkit.Deprioritized {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pollingLock := model.GetChannelPollingLock(id)
	if err := model.LockChannelMutexContext(ctx, pollingLock); err != nil {
		return err
	}
	defer pollingLock.Unlock()
	lease, err := m.acquireClusterLease(ctx, fmt.Sprintf("native-health/%d", id), 15*time.Second)
	if err != nil {
		return err
	}
	defer m.releaseClusterLease(lease)
	synced := false
	err = m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := m.controllerFence(tx); err != nil {
			return err
		}
		if err := fenceLease(tx, lease); err != nil {
			return err
		}
		query := tx.Where(clause.Eq{Column: "key", Value: state.Key})
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var current StateRecord
		if err := query.First(&current).Error; err != nil {
			return err
		}
		if current.Epoch != state.Epoch || current.Status != string(state.Phase) {
			return nil
		}
		var authoritative healthkit.State
		if err := common.UnmarshalJsonStr(string(current.Payload), &authoritative); err != nil {
			return err
		}
		if authoritative.Key != state.Key || authoritative.Epoch != state.Epoch || authoritative.Phase != state.Phase {
			return ErrConflict
		}
		query = tx.Where("id = ?", id)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var channel model.Channel
		if err := query.First(&channel).Error; err != nil {
			return err
		}
		beforeInfo, beforeStatus := channel.OtherInfo, channel.Status
		info := channel.GetOtherInfo()
		reason, _ := info["status_reason"].(string)
		owned := strings.HasPrefix(reason, nativeHealthOwner+state.Key+":")
		desired := common.ChannelStatusEnabled
		if authoritative.Phase == healthkit.Disabled {
			desired = common.ChannelStatusAutoDisabled
			if authoritative.Manual {
				desired = common.ChannelStatusManuallyDisabled
			}
		}
		if channel.Status == common.ChannelStatusManuallyDisabled && !authoritative.Manual && !allowManualEnable {
			return nil
		}
		if desired == common.ChannelStatusEnabled {
			if !owned || channel.Key == "" {
				return nil
			}
			if channel.ChannelInfo.IsMultiKey {
				usable := false
				for index := range channel.GetKeys() {
					status, exists := channel.ChannelInfo.MultiKeyStatusList[index]
					if !exists || status == common.ChannelStatusEnabled {
						usable = true
						break
					}
				}
				if !usable {
					return nil
				}
			}
		} else if channel.Status != common.ChannelStatusEnabled && !owned {
			return nil
		}
		written := beforeStatus != desired || (authoritative.Manual && owned && reason != fmt.Sprintf("%s%s:%d", nativeHealthOwner, state.Key, state.Epoch))
		if written {
			info["status_reason"] = fmt.Sprintf("%s%s:%d", nativeHealthOwner, state.Key, state.Epoch)
			info["status_time"] = time.Now().Unix()
			channel.SetOtherInfo(info)
			query = tx.Model(&model.Channel{}).Where("id = ? AND status = ?", id, beforeStatus)
			if beforeInfo == "" {
				query = query.Where("(other_info IS NULL OR other_info = ?)", "")
			} else {
				query = query.Where("other_info = ?", beforeInfo)
			}
			result := query.Updates(map[string]any{"status": desired, "other_info": channel.OtherInfo})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrConflict
			}
		} else if !owned {
			return nil
		}
		if err := model.SyncChannelHealthTransaction(tx, id, desired == common.ChannelStatusEnabled, written); err != nil {
			return err
		}
		synced = true
		return nil
	})
	if err != nil || !synced {
		return err
	}
	// Existing native synchronization notifies other processes. Reload the latest
	// committed status before refreshing this process, never a frozen caller value.
	if common.MemoryCacheEnabled {
		var channel model.Channel
		if err := m.db.WithContext(ctx).Select("id", "status").First(&channel, id).Error; err != nil {
			return err
		}
		model.CacheUpdateChannelStatus(id, channel.Status)
	}
	return nil
}
