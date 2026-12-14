package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxAttachmentSize = 500 << 20
	chunkSize         = 1 << 20
	uploadLifetime    = 24 * time.Hour
)

var attachmentID = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)

type attachment struct {
	ID, Name string
	Size     int64
	Pending  bool
	Remove   bool
}

func (f attachment) SizeLabel() string {
	if f.Size >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(f.Size)/(1<<20))
	}
	if f.Size >= 1<<10 {
		return fmt.Sprintf("%.1f KB", float64(f.Size)/(1<<10))
	}
	return fmt.Sprintf("%d B", f.Size)
}

func validFilename(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 255 || !utf8.ValidString(name) || strings.ContainsAny(name, "/\\:") {
		return false
	}
	return strings.IndexFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	}) == -1
}

// The client-supplied name is display metadata only. It never becomes a disk path.
func (a *app) startAttachment(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "无法读取附件信息", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.PostForm.Get("name"))
	size, err := strconv.ParseInt(r.PostForm.Get("size"), 10, 64)
	if !validFilename(name) || err != nil || size <= 0 {
		http.Error(w, "文件名无效或文件为空", http.StatusBadRequest)
		return
	}
	if size > maxAttachmentSize {
		http.Error(w, "单个附件不能超过 500 MB", http.StatusRequestEntityTooLarge)
		return
	}
	if err := os.MkdirAll(a.attachmentDir, 0700); err != nil {
		a.internalError(w, err)
		return
	}
	id := rand.Text()
	_, err = a.db.ExecContext(r.Context(),
		"INSERT INTO attachments (id, name, size, updated_at) VALUES (?, ?, ?, ?)", id, name, size, a.now().Unix())
	if err != nil {
		a.internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "chunkSize": chunkSize})
}

func (a *app) writeAttachment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 || offset >= maxAttachmentSize || !attachmentID.MatchString(id) {
		http.Error(w, "上传位置无效", http.StatusBadRequest)
		return
	}
	// Read one bounded chunk before taking the single SQLite connection.
	buf, err := io.ReadAll(r.Body)
	if err != nil || len(buf) == 0 || len(buf) > chunkSize {
		http.Error(w, "无法读取文件分片", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.internalError(w, err)
		return
	}
	defer tx.Rollback()
	var received, size int64
	err = tx.QueryRowContext(ctx, `SELECT received, size FROM attachments
		WHERE id = ? AND post_id IS NULL AND updated_at > ?`, id, a.now().Add(-uploadLifetime).Unix()).Scan(&received, &size)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	end := offset + int64(len(buf))
	if end == received {
		// The previous response may have been lost. Never append a retry twice.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if offset != received || end > size {
		http.Error(w, "上传位置与文件大小不符", http.StatusConflict)
		return
	}
	if err := a.writeChunk(id, offset, buf, end == size); err != nil {
		a.internalError(w, err)
		return
	}
	_, err = tx.ExecContext(ctx, "UPDATE attachments SET received = ?, updated_at = ? WHERE id = ?", end, a.now().Unix(), id)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) writeChunk(id string, offset int64, buf []byte, last bool) error {
	root, err := os.OpenRoot(a.attachmentDir)
	if err != nil {
		return err
	}
	defer root.Close()
	flags := os.O_WRONLY
	if offset == 0 {
		flags |= os.O_CREATE | os.O_TRUNC
	}
	f, err := root.OpenFile(id, flags, 0600)
	if err != nil {
		return err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() < offset {
		f.Close()
		return errors.New("incomplete attachment on disk")
	}
	// A failed transaction can leave an uncommitted tail. Overwrite it on retry.
	if _, err = f.WriteAt(buf, offset); err == nil && last {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func (a *app) cancelAttachment(w http.ResponseWriter, r *http.Request) {
	// Mark only unclaimed uploads for collection. Published files require a post revision.
	_, err := a.db.ExecContext(r.Context(), "UPDATE attachments SET updated_at = 0 WHERE id = ? AND post_id IS NULL", r.PathValue("id"))
	if err != nil {
		a.internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) updateAttachments(ctx context.Context, tx *sql.Tx, postID int64, add, remove []string) error {
	for _, id := range remove {
		result, err := tx.ExecContext(ctx, `UPDATE attachments SET post_id = NULL, updated_at = 0
			WHERE id = ? AND post_id = ?`, id, postID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return validationError("附件已变更，请重新打开文章")
		}
	}
	for _, id := range add {
		result, err := tx.ExecContext(ctx, `UPDATE attachments SET post_id = ? WHERE id = ?
			AND post_id IS NULL AND received = size AND updated_at > ?`, postID, id, a.now().Add(-uploadLifetime).Unix())
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return validationError("附件未传完、已过期或已被使用，请检查后重新上传")
		}
	}
	return nil
}

func (a *app) postAttachments(ctx context.Context, item post) ([]attachment, error) {
	if item.ID == 0 {
		return nil, nil
	}
	// A concurrent edit may have reverted the post to draft and added private files.
	rows, err := a.db.QueryContext(ctx, `SELECT f.id, f.name, f.size FROM attachments f
		JOIN posts p ON f.post_id = p.id WHERE p.id = ? AND p.revision = ? AND f.received = f.size
		ORDER BY f.rowid`, item.ID, item.Revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []attachment
	for rows.Next() {
		var f attachment
		if err := rows.Scan(&f.ID, &f.Name, &f.Size); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

// Preserve uploaded files and pending removals across ordinary validation errors.
func (a *app) renderEditor(w http.ResponseWriter, r *http.Request, code int, data view) {
	files, err := a.postAttachments(r.Context(), data.Post)
	if err != nil {
		a.internalError(w, err)
		return
	}
	for i := range files {
		files[i].Remove = slices.Contains(r.PostForm["remove_file"], files[i].ID)
	}
	for _, id := range r.PostForm["add_file"] {
		f := attachment{ID: id, Pending: true}
		err := a.db.QueryRowContext(r.Context(), `SELECT name, size FROM attachments WHERE id = ?
			AND post_id IS NULL AND received = size AND updated_at > ?`, id, a.now().Add(-uploadLifetime).Unix()).Scan(&f.Name, &f.Size)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			a.internalError(w, err)
			return
		}
		files = append(files, f)
	}
	data.Attachments = files
	a.render(w, code, "edit", data)
}

func (a *app) downloadAttachment(w http.ResponseWriter, r *http.Request) {
	a.serveAttachment(w, r, false)
}

func (a *app) adminDownload(w http.ResponseWriter, r *http.Request) {
	a.serveAttachment(w, r, true)
}

func (a *app) serveAttachment(w http.ResponseWriter, r *http.Request, admin bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := r.PathValue("id")
	if !attachmentID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var name string
	var size int64
	err := a.db.QueryRowContext(r.Context(), `SELECT f.name, f.size FROM attachments f
		LEFT JOIN posts p ON f.post_id = p.id WHERE f.id = ? AND f.received = f.size
		AND (p.publish_at <= ? OR (? AND (p.id IS NOT NULL OR f.updated_at > ?)))`,
		id, a.now().Unix(), admin, a.now().Add(-uploadLifetime).Unix()).Scan(&name, &size)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	f, err := os.OpenInRoot(a.attachmentDir, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("ETag", strconv.Quote(id))
	// Keep the write timeout as an idle limit for large transfers.
	http.ServeContent(downloadWriter{w}, r, name, info.ModTime(), f)
}

type downloadWriter struct{ http.ResponseWriter }

func (w downloadWriter) Write(p []byte) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(30 * time.Second))
	return w.ResponseWriter.Write(p)
}

// Claim expired, unassociated rows before removing their files. Marked rows cannot
// be published or resumed, even if cleanup is interrupted and retried later.
func (a *app) cleanAttachments(ctx context.Context) error {
	rows, err := a.db.QueryContext(ctx, `UPDATE attachments SET updated_at = 0
		WHERE post_id IS NULL AND updated_at <= ? RETURNING id`, a.now().Add(-uploadLifetime).Unix())
	if err != nil {
		return err
	}
	ids, err := sqlRowsIDs(rows)
	if err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		if !attachmentID.MatchString(id) {
			continue
		}
		if err := os.Remove(filepath.Join(a.attachmentDir, id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, err)
			continue
		}
		if _, err := a.db.ExecContext(ctx, "DELETE FROM attachments WHERE id = ? AND post_id IS NULL AND updated_at = 0", id); err != nil {
			return err
		}
	}
	return errors.Join(failures...)
}

func sqlRowsIDs(rows *sql.Rows) ([]string, error) {
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
