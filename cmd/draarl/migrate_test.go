package main

import (
	"errors"
	"strings"
	"testing"

	"draarl/internal/config"
	"draarl/internal/gormdb"
)

func TestMigrationExitCode(t *testing.T) {
	if got := migrationExitCode(&gormdb.MigrationCheckResult{NeedsMigration: false}, nil); got != exitCodeMigrationUpToDate {
		t.Fatalf("up-to-date exit code=%d want=%d", got, exitCodeMigrationUpToDate)
	}
	if got := migrationExitCode(&gormdb.MigrationCheckResult{NeedsMigration: true}, nil); got != exitCodeMigrationRequired {
		t.Fatalf("required exit code=%d want=%d", got, exitCodeMigrationRequired)
	}
	if got := migrationExitCode(nil, nil); got != exitCodeMigrationError {
		t.Fatalf("nil result exit code=%d want=%d", got, exitCodeMigrationError)
	}
	if got := migrationExitCode(&gormdb.MigrationCheckResult{NeedsMigration: false}, errors.New("boom")); got != exitCodeMigrationError {
		t.Fatalf("error exit code=%d want=%d", got, exitCodeMigrationError)
	}
}

func TestFormatMigrationCheckSummary(t *testing.T) {
	upToDate := formatMigrationCheckSummary(&gormdb.MigrationCheckResult{
		NeedsMigration: false,
		CurrentVersion: 5,
		Fingerprint:    "v5:abc",
	})
	if !strings.Contains(upToDate, "migration_up_to_date") || !strings.Contains(upToDate, "version=5") || !strings.Contains(upToDate, "fingerprint=v5:abc") {
		t.Fatalf("unexpected up-to-date summary: %q", upToDate)
	}

	required := formatMigrationCheckSummary(&gormdb.MigrationCheckResult{
		NeedsMigration: true,
		AppliedVersion: 4,
		CurrentVersion: 5,
		Fingerprint:    "v5:def",
		Reasons:        []string{"applied migration version 4 is behind current version 5", "missing table foo"},
	})
	if !strings.Contains(required, "migration_required") || !strings.Contains(required, "missing table foo") {
		t.Fatalf("unexpected required summary: %q", required)
	}
}

func TestCheckDatabaseMigrationRejectsInvalidOriginsBeforeDB(t *testing.T) {
	previousRelease := config.IsReleaseBuild()
	config.SetReleaseBuild(true)
	t.Cleanup(func() {
		config.SetReleaseBuild(previousRelease)
	})

	cfg := &config.Configuration{}
	cfg.Web.AllowedOrigins = []string{"not-a-valid-origin"}

	code, res, err := checkDatabaseMigration(cfg)
	if code != exitCodeMigrationError || res != nil || err == nil {
		t.Fatalf("code=%d res=%v err=%v, want error before DB connect", code, res, err)
	}
	if !strings.Contains(err.Error(), "invalid allowed origins") {
		t.Fatalf("unexpected error: %v", err)
	}
}
