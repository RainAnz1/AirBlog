package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"
)

type config struct {
	addr, dbPath, password, timezone string
	secureCookies                    bool
	trustedProxies                   []netip.Prefix
}

type app struct {
	db            *sql.DB
	attachmentDir string
	now           func() time.Time
	zone          *time.Location
	adminPassword [sha256.Size]byte
	config        config
	loginAttempts loginLimiter
	turnstile     turnstile
	webTemplates  *template.Template
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func readConfig() (config, error) {
	cfg := config{
		addr: env("AIRBLOG_ADDR", "127.0.0.1:8080"), dbPath: env("AIRBLOG_DB", "data/airblog.sqlite3"),
		password: os.Getenv("AIRBLOG_ADMIN_PASSWORD"), timezone: env("AIRBLOG_TIMEZONE", "Asia/Shanghai"),
	}
	var err error
	cfg.secureCookies, err = strconv.ParseBool(env("AIRBLOG_SECURE_COOKIES", "false"))
	if err != nil {
		return cfg, fmt.Errorf("AIRBLOG_SECURE_COOKIES: %w", err)
	}
	for entry := range strings.SplitSeq(os.Getenv("AIRBLOG_TRUSTED_PROXIES"), ",") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return cfg, fmt.Errorf("AIRBLOG_TRUSTED_PROXIES: %w", err)
		}
		cfg.trustedProxies = append(cfg.trustedProxies, prefix)
	}
	return cfg, nil
}

func openApp(ctx context.Context, cfg config) (*app, error) {
	if len(cfg.password) < 12 {
		return nil, errors.New("set AIRBLOG_ADMIN_PASSWORD to at least 12 bytes")
	}
	zone, err := time.LoadLocation(cfg.timezone)
	if err != nil {
		return nil, fmt.Errorf("AIRBLOG_TIMEZONE: %w", err)
	}
	dbPath, err := filepath.Abs(cfg.dbPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	query := url.Values{"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)"}}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(dbPath), RawQuery: query.Encode()}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// This single-instance blog serializes writes and keeps SQLite's connection cache small.
	db.SetMaxOpenConns(1)
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize SQLite: %w", err)
	}
	password := sha256.Sum256([]byte(cfg.password))
	cfg.password = ""
	app := &app{db: db, now: time.Now, zone: zone, adminPassword: password, config: cfg}
	app.attachmentDir = dbPath + ".attachments"
	if err := app.turnstile.load(dbPath + ".turnstile.json"); err != nil {
		db.Close()
		return nil, err
	}
	app.webTemplates = app.templates()
	return app, nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 2 {
		return nil
	}
	if version != 0 && version != 1 {
		return fmt.Errorf("unsupported database version %d", version)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS posts (
			id INTEGER PRIMARY KEY, title TEXT NOT NULL, slug TEXT NOT NULL UNIQUE,
			markdown TEXT NOT NULL, publish_at INTEGER, updated_at INTEGER NOT NULL,
			revision INTEGER NOT NULL DEFAULT 1
		);
		CREATE INDEX IF NOT EXISTS posts_publish_at ON posts(publish_at DESC, id DESC);
		CREATE INDEX IF NOT EXISTS posts_updated_at ON posts(updated_at DESC, id DESC);
		CREATE TABLE IF NOT EXISTS sessions (digest BLOB PRIMARY KEY, expires INTEGER NOT NULL);
		CREATE TABLE IF NOT EXISTS agents (
			id INTEGER PRIMARY KEY, name TEXT NOT NULL, permission TEXT NOT NULL,
			digest BLOB NOT NULL UNIQUE, created_at INTEGER NOT NULL, revoked_at INTEGER
		);
		CREATE TABLE IF NOT EXISTS visits (
			id INTEGER PRIMARY KEY, path TEXT NOT NULL, ip TEXT NOT NULL, visited_at INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS visits_time ON visits(visited_at DESC, id DESC);
		CREATE TABLE IF NOT EXISTS attachments (
			id TEXT PRIMARY KEY, post_id INTEGER REFERENCES posts(id),
			name TEXT NOT NULL, size INTEGER NOT NULL, received INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS attachments_post ON attachments(post_id, updated_at);
		PRAGMA user_version = 2;
	`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func run() error {
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app, err := openApp(ctx, cfg)
	if err != nil {
		return err
	}
	defer app.db.Close()
	app.cleanRecords(ctx)
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				app.cleanRecords(ctx)
			}
		}
	}()
	server := &http.Server{
		Addr: cfg.addr, Handler: app.routes(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 20 * time.Second, WriteTimeout: 30 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10,
	}
	serveError := make(chan error, 1)
	go func() { serveError <- server.ListenAndServe() }()
	slog.Info("AirBlog", "address", cfg.addr, "admin", "/admin/")
	select {
	case err := <-serveError:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func main() {
	if err := run(); err != nil {
		slog.Error("AirBlog stopped", "error", err)
		os.Exit(1)
	}
}
