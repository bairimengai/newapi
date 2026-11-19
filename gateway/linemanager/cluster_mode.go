package linemanager

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const deploymentModeIdentity = 2

var ErrDeploymentModeConflict = errors.New("database deployment mode differs; stop every instance and use the offline mode migration command")

// ID 1 remains the cluster namespace. ID 2 is a persistent mode interlock, not
// a heartbeat: a delayed or paused standalone process must never expire into
// permission for a cluster to start alongside its unfenced workers.
func claimDeploymentMode(tx *gorm.DB, requested string) error {
	// Write before reading: SQLite cannot reliably upgrade competing read
	// snapshots, and MySQL must not infer identity from an older snapshot.
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ClusterIdentity{ID: deploymentModeIdentity, Namespace: "uninitialized"}).Error; err != nil {
		return err
	}
	query := tx.Where("id = ?", deploymentModeIdentity)
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var mode ClusterIdentity
	if err := query.First(&mode).Error; err != nil {
		return err
	}
	if mode.Namespace == "uninitialized" {
		mode.Namespace = requested
		var namespace ClusterIdentity
		err := tx.First(&namespace, 1).Error
		if err == nil {
			mode.Namespace = "cluster"
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Model(&ClusterIdentity{}).Where("id = ?", deploymentModeIdentity).Update("namespace", mode.Namespace).Error; err != nil {
			return err
		}
	}
	if mode.Namespace != requested {
		return ErrDeploymentModeConflict
	}
	return nil
}

// ChangeDeploymentModeOffline is used only by the explicit offline CLI, never
// by startup or an HTTP endpoint. The operator must stop ALL versions first;
// an old binary cannot honor this interlock, and absence of active DB rows is
// not proof that an idle standalone process has stopped.
func ChangeDeploymentModeOffline(ctx context.Context, db *gorm.DB, from, to string) error {
	if (from != "standalone" && from != "cluster") || (to != "standalone" && to != "cluster") || from == to {
		return errors.New("distinct explicit source and target deployment modes are required")
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := claimDeploymentMode(tx, from); err != nil {
			return err
		}
		now, err := databaseMillis(tx)
		if err != nil {
			return err
		}
		for _, check := range []struct {
			model any
			where string
			args  []any
			name  string
		}{
			{&ClusterNode{}, "heartbeat >= ?", []any{now - 45000}, "recent node heartbeat"},
			{&ClusterLease{}, "expires_at > ?", []any{now}, "active coordination lease"},
			{&ClusterAdmission{}, "expires_at > ?", []any{now}, "active request admission"},
			{&Trace{}, "status = ?", []any{"running"}, "running request trace"},
			{&AttemptRecord{}, "phase = ?", []any{"running"}, "running request attempt"},
			{&ProbeAttempt{}, "status = ?", []any{"reserved"}, "unresolved running probe"},
			{&ProbeTask{}, "status = ?", []any{"running"}, "running probe task"},
			{&ExportJob{}, "status = ?", []any{"running"}, "running export"},
			{&Notification{}, "status = ?", []any{"sending"}, "unresolved mail delivery"},
		} {
			var count int64
			if err := tx.Model(check.model).Where(check.where, check.args...).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return fmt.Errorf("offline mode migration refused: %s", check.name)
			}
		}
		result := tx.Model(&ClusterIdentity{}).Where("id = ? AND namespace = ?", deploymentModeIdentity, from).Update("namespace", to)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrDeploymentModeConflict
		}
		return nil
	})
}
