package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"draarl/internal/config"
	"draarl/internal/gormdb"
)

const (
	exitCodeMigrationUpToDate = 0
	exitCodeMigrationError    = 1
	exitCodeMigrationRequired = 10
)

// migrateDatabaseOnly runs before Redis, authentication, background workers and
// network listeners are initialized by the normal startup path.
func migrateDatabaseOnly(cfg *config.Configuration) error {
	if err := gormdb.Init(&gormdb.Config{
		DSN:          cfg.GetDSN(),
		MaxOpenConns: cfg.Database.MaxOpenConns,
		MaxIdleConns: cfg.Database.MaxIdleConns,
		MaxLifetime:  cfg.Database.MaxLifetime,
		MaxIdleTime:  cfg.Database.MaxIdleTime,
		LogLevel:     "error",
		Timezone:     cfg.Database.Timezone,
	}); err != nil {
		return err
	}
	defer func() { _ = gormdb.Close() }()
	return gormdb.AutoMigrate()
}

// checkDatabaseMigration performs read-only configuration and database checks
// before stopping the running service.
func checkDatabaseMigration(cfg *config.Configuration) (int, *gormdb.MigrationCheckResult, error) {
	if err := cfg.ValidateAllowedOrigins(); err != nil {
		return exitCodeMigrationError, nil, fmt.Errorf("invalid allowed origins configuration: %w", err)
	}
	if err := gormdb.Init(&gormdb.Config{
		DSN:          cfg.GetDSN(),
		MaxOpenConns: cfg.Database.MaxOpenConns,
		MaxIdleConns: cfg.Database.MaxIdleConns,
		MaxLifetime:  cfg.Database.MaxLifetime,
		MaxIdleTime:  cfg.Database.MaxIdleTime,
		LogLevel:     "error",
		Timezone:     cfg.Database.Timezone,
	}); err != nil {
		return exitCodeMigrationError, nil, err
	}
	defer func() { _ = gormdb.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := gormdb.CheckMigrationStatusContext(ctx)
	if err != nil {
		return exitCodeMigrationError, nil, err
	}
	return migrationExitCode(result, nil), result, nil
}

func migrationExitCode(result *gormdb.MigrationCheckResult, err error) int {
	if err != nil || result == nil {
		return exitCodeMigrationError
	}
	if result.NeedsMigration {
		return exitCodeMigrationRequired
	}
	return exitCodeMigrationUpToDate
}

func formatMigrationCheckSummary(result *gormdb.MigrationCheckResult) string {
	if result == nil {
		return "migration_error: empty result"
	}
	if !result.NeedsMigration {
		return fmt.Sprintf("migration_up_to_date version=%d fingerprint=%s", result.CurrentVersion, result.Fingerprint)
	}
	return fmt.Sprintf(
		"migration_required applied=%d target=%d fingerprint=%s reasons=%s",
		result.AppliedVersion,
		result.CurrentVersion,
		result.Fingerprint,
		strings.Join(result.Reasons, "; "),
	)
}
