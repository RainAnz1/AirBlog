package main

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"go.yaml.in/yaml/v3"
)

func (a *app) exportPosts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var upperID int64
	if err := a.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id), 0) FROM posts").Scan(&upperID); err != nil {
		a.internalError(w, err)
		return
	}
	now := a.now()
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", "attachment; filename=\"airblog-posts-"+now.In(a.zone).Format("2006-01-02")+".zip\"")
	h.Set("Cache-Control", "private, no-store")
	if r.Method == http.MethodHead {
		return
	}
	if err := a.writePostsZIP(ctx, downloadWriter{w}, upperID); err != nil {
		if ctx.Err() == nil {
			slog.Error("AirBlog post export", "error", err)
		}
		// An error page appended to an in-flight download would corrupt it.
		panic(http.ErrAbortHandler)
	}
}

func (a *app) writePostsZIP(ctx context.Context, out io.Writer, upperID int64) error {
	archive := zip.NewWriter(out)
	// Release the single SQLite connection before compression or network I/O.
	// New posts must not extend a download that's already in progress.
	for after := int64(0); after < upperID; {
		// A scheduled post can go live while earlier entries are downloading.
		item, err := scanPost(a.db.QueryRowContext(ctx, "SELECT "+postColumns+
			" FROM posts WHERE id > ? AND id <= ? AND trashed_at IS NULL ORDER BY id LIMIT 1", after, upperID), a.now())
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		if err := writePostFile(archive, item); err != nil {
			return err
		}
		after = item.ID
	}
	// Only complete exports get a central directory.
	return archive.Close()
}

func writePostFile(archive *zip.Writer, item post) error {
	// The numeric prefix keeps names unique even when the slug is shortened.
	name := fmt.Sprintf("posts/%04d", item.ID)
	if validSlug(item.Slug) {
		name += fmt.Sprintf("-%.40s", item.Slug)
	}
	header := &zip.FileHeader{Name: name + ".md", Method: zip.Deflate, Modified: item.UpdatedAt}
	header.SetMode(0600)
	file, err := archive.CreateHeader(header)
	if err != nil {
		return err
	}
	// Status and publication time are informational. Import always starts a draft.
	metadata, err := yaml.Marshal(struct {
		Title     string     `yaml:"title"`
		Slug      string     `yaml:"slug"`
		Backup    bool       `yaml:"airblog_draft"`
		Status    string     `yaml:"status"`
		PublishAt *time.Time `yaml:"publish_at,omitempty"`
	}{item.Title, item.Slug, true, item.Status, item.PublishAt})
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(file, "---\n%s---\n", metadata); err != nil {
		return err
	}
	_, err = io.WriteString(file, item.Markdown)
	return err
}
