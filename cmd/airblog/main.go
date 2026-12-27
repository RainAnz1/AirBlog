package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"
)

type config struct {
	addr, dbPath, password, timezone   string
	siteName, siteDescription, siteURL string
	secureCookies                     bool
	trustedProxies                    []netip.Prefix
}

type app struct {
	db            *sql.DB
	attachmentDir string
	uploadMu      sync.Mutex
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
		siteName: os.Getenv("AIRBLOG_SITE_NAME"), siteDescription: os.Getenv("AIRBLOG_SITE_DESCRIPTION"),
		siteURL: os.Getenv("AIRBLOG_SITE_URL"),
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

// Use an explicit public origin for canonical links and machine-readable
// feeds. Do not infer the scheme or hostname from a proxy request.
func (cfg *config) normalizeSite() error {
	cfg.siteName = strings.TrimSpace(cfg.siteName)
	cfg.siteDescription = strings.TrimSpace(cfg.siteDescription)
	cfg.siteURL = strings.TrimSpace(cfg.siteURL)
	if cfg.siteName == "" {
		cfg.siteName = "AirBlog"
	}
	if !validSingleLine(cfg.siteName, 60) {
		return errors.New("AIRBLOG_SITE_NAME must be a single line of up to 60 characters")
	}
	if cfg.siteDescription != "" && !validSingleLine(cfg.siteDescription, 200) {
		return errors.New("AIRBLOG_SITE_DESCRIPTION must be a single line of up to 200 characters")
	}
	if cfg.siteURL == "" {
		return nil
	}
	u, err := url.Parse(cfg.siteURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawPath != "" || strings.ContainsAny(cfg.siteURL, "?#") ||
		strings.HasSuffix(u.Host, ":") {
		return errors.New("AIRBLOG_SITE_URL must be an HTTP or HTTPS origin without a path, query, credentials or fragment")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return errors.New("AIRBLOG_SITE_URL must use a valid port")
		}
	}
	cfg.siteURL = u.Scheme + "://" + u.Host
	return nil
}

func openApp(ctx context.Context, cfg config) (*app, error) {
	if len(cfg.password) < 12 {
		return nil, errors.New("set AIRBLOG_ADMIN_PASSWORD to at least 12 bytes")
	}
	if err := cfg.normalizeSite(); err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation(cfg.timezone)
	if err != nil {
		return nil, fmt.Errorf("AIRBLOG_TIMEZONE: %w", err)
	}
	dbPath, err := filepath.Abs(cfg.dbPath)
	if err != nil {
		return nil, err
	}
	// Fail on configuration or embedded template errors before upgrading a database.
	password := sha256.Sum256([]byte(cfg.password))
	cfg.password = ""
	app := &app{now: time.Now, zone: zone, adminPassword: password, config: cfg, attachmentDir: dbPath + ".attachments"}
	if err := app.turnstile.load(dbPath + ".turnstile.json"); err != nil {
		return nil, err
	}
	app.webTemplates = app.templates()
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
	app.db = db
	return app, nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 4 {
		return nil
	}
	if version < 0 || version > 3 {
		return fmt.Errorf("unsupported database version %d", version)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if version < 3 {
		if _, err := tx.ExecContext(ctx, schemaV3); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, schemaV4); err != nil {
		return err
	}
	return tx.Commit()
}

const schemaV3 = `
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
		ALTER TABLE posts ADD COLUMN trashed_at INTEGER;
		CREATE INDEX posts_trashed_at ON posts(trashed_at DESC, id DESC) WHERE trashed_at IS NOT NULL;
		CREATE TABLE post_sequence (last_id INTEGER NOT NULL);
		INSERT INTO post_sequence SELECT COALESCE(MAX(id), 0) FROM posts;
	`

const schemaV4 = `
		ALTER TABLE attachments ADD COLUMN inline_image INTEGER NOT NULL DEFAULT 0;
		ALTER TABLE attachments ADD COLUMN in_body INTEGER NOT NULL DEFAULT 0;
		CREATE TABLE post_history (
			post_id INTEGER NOT NULL REFERENCES posts(id), revision INTEGER NOT NULL,
			title TEXT NOT NULL, slug TEXT NOT NULL, updated_at INTEGER NOT NULL,
			markdown TEXT NOT NULL, PRIMARY KEY (post_id, revision)
		) WITHOUT ROWID;
		CREATE TRIGGER save_post_history BEFORE UPDATE OF title, slug, markdown ON posts
		WHEN OLD.title <> NEW.title OR OLD.slug <> NEW.slug OR OLD.markdown <> NEW.markdown
		BEGIN
			INSERT INTO post_history (post_id, revision, title, slug, updated_at, markdown)
			VALUES (OLD.id, OLD.revision, OLD.title, OLD.slug, OLD.updated_at, OLD.markdown);
			DELETE FROM post_history WHERE post_id = OLD.id AND revision NOT IN (
				SELECT revision FROM post_history WHERE post_id = OLD.id ORDER BY revision DESC LIMIT 10
			);
		END;
		CREATE TRIGGER purge_post_history AFTER DELETE ON posts
		BEGIN
			DELETE FROM post_history WHERE post_id = OLD.id;
		END;
		PRAGMA user_version = 4;
	`

func run() error {
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx, cfg)
}

func serve(ctx context.Context, cfg config) error {
	// Keep the port reserved across migration. A failed bind must leave the
	// database usable by the previous version that may still be running.
	var lc net.ListenConfig
	listener, err := lc.Listen(ctx, "tcp", cfg.addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	app, err := openApp(ctx, cfg)
	if err != nil {
		return err
	}
	// Start serving without waiting for old attachment files to be removed.
	// Keep one cleanup worker and stop it before closing SQLite.
	cleanupCtx, stopCleanup := context.WithCancel(ctx)
	var cleanup sync.WaitGroup
	defer func() {
		stopCleanup()
		cleanup.Wait()
		app.db.Close()
	}()
	cleanup.Go(func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			app.cleanRecords(cleanupCtx)
			select {
			case <-cleanupCtx.Done():
				return
			case <-ticker.C:
			}
		}
	})
	server := &http.Server{
		Addr: cfg.addr, Handler: app.routes(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 20 * time.Second, WriteTimeout: 30 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10,
	}
	defer server.Close() // Close remaining connections on a serve error or shutdown timeout.
	serveError := make(chan error, 1)
	go func() { serveError <- server.Serve(listener) }()
	slog.Info("AirBlog", "address", listener.Addr().String(), "admin", "/admin/")
	select {
	case err := <-serveError:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := server.Shutdown(shutdown)
		<-serveError
		return err
	}
}

func main() {
	if err := run(); err != nil {
		slog.Error("AirBlog stopped", "error", err)
		os.Exit(1)
	}
}
