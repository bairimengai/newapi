// Run from gateway: go run ../scripts/change-deployment-mode.go -help
// This command never migrates schema or starts gateway/background workers.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/linemanager"
	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	flags := flag.NewFlagSet("change-deployment-mode", flag.ContinueOnError)
	engine := flags.String("engine", "", "sqlite, mysql or postgres")
	database := flags.String("database", "", "exact connected database name; absolute database file path for SQLite")
	from := flags.String("from", "", "expected existing mode: standalone or cluster")
	to := flags.String("to", "", "target mode: standalone or cluster")
	stopped := flags.Bool("confirm-all-services-stopped", false, "confirm every gateway/control/standalone process, including old versions, has stopped")
	apply := flags.Bool("apply", false, "apply the offline mode change after all checks pass")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if !*apply || !*stopped || *database == "" || flags.NArg() != 0 {
		return errors.New("requires -apply, -confirm-all-services-stopped, exact -database, -engine, -from and -to; stop all services and back up the database first")
	}
	if (*from != "standalone" && *from != "cluster") || (*to != "standalone" && *to != "cluster") || *from == *to {
		return errors.New("source and target must be distinct explicit standalone/cluster modes")
	}
	var dialect gorm.Dialector
	switch *engine {
	case "sqlite":
		path, _, _ := strings.Cut(os.Getenv("SQLITE_PATH"), "?")
		if !filepath.IsAbs(path) || !filepath.IsAbs(*database) {
			return errors.New("SQLite requires existing absolute SQLITE_PATH and -database paths")
		}
		actual, err := filepath.EvalSymlinks(path)
		if err != nil {
			return errors.New("SQLite database file does not exist")
		}
		expected, err := filepath.EvalSymlinks(*database)
		if err != nil || actual != expected {
			return errors.New("SQLite database identity does not match -database")
		}
		dialect = sqlite.Open(os.Getenv("SQLITE_PATH"))
	case "mysql":
		if os.Getenv("SQL_DSN") == "" {
			return errors.New("SQL_DSN must be provided through the local environment")
		}
		dialect = mysql.Open(os.Getenv("SQL_DSN"))
	case "postgres":
		if os.Getenv("SQL_DSN") == "" {
			return errors.New("SQL_DSN must be provided through the local environment")
		}
		dialect = postgres.Open(os.Getenv("SQL_DSN"))
	default:
		return errors.New("unsupported database engine")
	}
	db, err := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return errors.New("database connection failed; verify local environment without sharing credentials")
	}
	pool, err := db.DB()
	if err != nil {
		return errors.New("database connection unavailable")
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if *engine != "sqlite" {
		query := "SELECT DATABASE()"
		if *engine == "postgres" {
			query = "SELECT current_database()"
		}
		var name string
		if err := db.WithContext(ctx).Raw(query).Scan(&name).Error; err != nil || name != *database {
			return errors.New("connected database identity does not match -database")
		}
	}
	if err := linemanager.ChangeDeploymentModeOffline(ctx, db, *from, *to); err != nil {
		return fmt.Errorf("deployment mode unchanged: %w", err)
	}
	fmt.Printf("Changed database %s deployment mode from %s to %s. Start only the target mode. Existing cluster namespace and unresolved historical budgets are retained.\n", *database, *from, *to)
	return nil
}
