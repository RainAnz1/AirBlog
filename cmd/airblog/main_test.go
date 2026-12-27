package main

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

// Recreate older schemas in disposable test databases without replacing their posts.
const downgradeToV3 = `
	DROP TRIGGER save_post_history;
	DROP TRIGGER purge_post_history;
	DROP TABLE post_history;
	ALTER TABLE attachments DROP COLUMN in_body;
	ALTER TABLE attachments DROP COLUMN inline_image;
	PRAGMA user_version = 3;`

const downgradeToV2 = downgradeToV3 + `
	DROP INDEX posts_trashed_at;
	ALTER TABLE posts DROP COLUMN trashed_at;
	DROP TABLE post_sequence;
	PRAGMA user_version = 2;`

func TestFailedV4UpgradeRollsBackToV2(t *testing.T) {
	a, _ := testApp(t)
	ctx := t.Context()
	// Fail after both the v3 changes and the first ALTER TABLE of v4.
	if _, err := a.db.ExecContext(ctx, downgradeToV2+`CREATE TABLE post_history (reserved INTEGER);`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, a.db); err == nil {
		t.Fatal("expected the conflicting history table to block the upgrade")
	}
	var version int
	if err := a.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		t.Fatalf("failed migration left version %d: %v", version, err)
	}
	if _, err := a.db.ExecContext(ctx, "DROP TABLE post_history"); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, a.db); err != nil {
		t.Fatalf("could not retry the entire migration: %v", err)
	}
	if err := a.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 4 {
		t.Fatalf("retry left version %d: %v", version, err)
	}
}

func TestOccupiedPortLeavesV2DatabaseUntouched(t *testing.T) {
	a, _ := testApp(t)
	ctx := t.Context()
	if _, err := a.db.ExecContext(ctx, downgradeToV2); err != nil {
		t.Fatal(err)
	}
	// Hold the actual loopback socket for the entire startup attempt.
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	cfg := a.config
	cfg.addr, cfg.password = occupied.Addr().String(), testPassword
	if err := serve(ctx, cfg); !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("expected an occupied port, got %v", err)
	}
	var version int
	if err := a.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatalf("failed startup migrated the existing database to v%d", version)
	}
}
