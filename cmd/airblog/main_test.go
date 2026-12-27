package main

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

func TestOccupiedPortLeavesV2DatabaseUntouched(t *testing.T) {
	a, _ := testApp(t)
	ctx := t.Context()
	if _, err := a.db.ExecContext(ctx, `DROP INDEX posts_trashed_at; ALTER TABLE posts DROP COLUMN trashed_at;
		DROP TABLE post_sequence; PRAGMA user_version = 2;`); err != nil {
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
