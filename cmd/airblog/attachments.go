package main

import (
	"bytes"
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
var errUploadConflict = errors.New("分片与已上传的文件不一致，请重新上传")

type attachment struct {
	ID, Name string
	Size     int64
	Inline   bool
	Pending  bool
	Remove   bool
}

// Only a failed add_file can be retried as a fresh upload.
type invalidUploadError struct{ ID string }

func (e *invalidUploadError) Error() string {
	return "附件未传完、已过期或已被使用，请检查后重新上传"
}

func (e *invalidUploadError) Unwrap() error { return validationError(e.Error()) }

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
	inline := r.PostForm.Get("inline") == "1"
	size, err := strconv.ParseInt(r.PostForm.Get("size"), 10, 64)
	if !validFilename(name) || err != nil || size <= 0 {
		http.Error(w, "文件名无效或文件为空", http.StatusBadRequest)
		return
	}
	if inline && size > maxImageSize {
		http.Error(w, "单张正文图片不能超过 10 MiB", http.StatusRequestEntityTooLarge)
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
		"INSERT INTO attachments (id, name, size, inline_image, updated_at) VALUES (?, ?, ?, ?, ?)",
		id, name, size, inline, a.now().Unix())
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
	// Browser uploads normally have a known size. Allocate just one buffer
	// per chunk; the route also bounds requests with no Content-Length.
	var buf []byte
	if r.ContentLength > 0 && r.ContentLength <= chunkSize {
		buf = make([]byte, int(r.ContentLength))
		_, err = io.ReadFull(r.Body, buf)
	} else if r.ContentLength < 0 {
		buf, err = io.ReadAll(r.Body)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || os.IsTimeout(err) {
		http.Error(w, "分片传输中断，请重试。", http.StatusRequestTimeout)
		return
	}
	if err != nil || len(buf) == 0 || len(buf) > chunkSize {
		http.Error(w, "无法读取文件分片", http.StatusBadRequest)
		return
	}
	err = a.storeChunk(r.Context(), id, offset, buf)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, sql.ErrNoRows):
		http.NotFound(w, r)
	case errors.Is(err, errUploadConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, errUnsupportedImage):
		http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
	case r.Context().Err() == nil:
		a.internalError(w, err)
	}
}

// This single-instance blog serializes file writes independently of SQLite.
// In particular, a slow final Sync must not block page reads or draft saves.
func (a *app) storeChunk(ctx context.Context, id string, offset int64, buf []byte) error {
	a.uploadMu.Lock()
	defer a.uploadMu.Unlock()
	var received, size int64
	var inline bool
	err := a.db.QueryRowContext(ctx, `SELECT received, size, inline_image FROM attachments
		WHERE id = ? AND post_id IS NULL AND updated_at > ?`, id, a.now().Add(-uploadLifetime).Unix()).Scan(&received, &size, &inline)
	if err != nil {
		return err
	}
	end := offset + int64(len(buf))
	retry := end == received
	switch {
	case retry:
		// Only acknowledge a lost response when the bytes are actually on disk.
		err = a.checkChunk(id, offset, buf)
	case offset != received || end > size:
		return errUploadConflict
	default:
		err = a.writeChunk(id, offset, buf, end == size)
	}
	// Validate the assembled file before marking it complete, including on
	// retries where only the final chunk has been compared with the client.
	if err == nil && inline && end == size {
		err = a.validateImageUpload(id)
	}
	if errors.Is(err, os.ErrNotExist) {
		return errUploadConflict
	}
	if err != nil || retry {
		return err
	}
	// Cancellation during the write must win. Never revive a discarded file.
	now := a.now()
	result, err := a.db.ExecContext(ctx, `UPDATE attachments SET received = ?, updated_at = ?
		WHERE id = ? AND received = ? AND post_id IS NULL AND updated_at > ?`,
		end, now.Unix(), id, offset, now.Add(-uploadLifetime).Unix())
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errUploadConflict
	}
	return nil
}

func (a *app) checkChunk(id string, offset int64, buf []byte) error {
	f, err := os.OpenInRoot(a.attachmentDir, id)
	if err != nil {
		return err
	}
	defer f.Close()
	stored := make([]byte, len(buf))
	if _, err := f.ReadAt(stored, offset); err != nil && !errors.Is(err, io.EOF) {
		return err
	} else if err != nil || !bytes.Equal(stored, buf) {
		return errUploadConflict
	}
	return nil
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
	info, err := f.Stat()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	if !info.Mode().IsRegular() || info.Size() < offset {
		f.Close()
		return errUploadConflict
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

// Stat only newly added uploads, before taking the database connection.
// The claim below checks this size against the completed upload in SQLite.
func (a *app) pendingFiles(ids []string) ([]attachment, error) {
	files := make([]attachment, 0, len(ids))
	for _, id := range ids {
		if !attachmentID.MatchString(id) {
			return nil, &invalidUploadError{ID: id}
		}
		info, err := os.Lstat(filepath.Join(a.attachmentDir, id))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err != nil || !info.Mode().IsRegular() {
			return nil, &invalidUploadError{ID: id}
		}
		files = append(files, attachment{ID: id, Size: info.Size()})
	}
	return files, nil
}

func (a *app) updateAttachments(ctx context.Context, tx *sql.Tx, postID int64, add []attachment, remove []string) error {
	for _, id := range remove {
		result, err := tx.ExecContext(ctx, `UPDATE attachments SET post_id = NULL, updated_at = 0
			WHERE id = ? AND post_id = ?`, id, postID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return validationError("附件已变更，请重新打开文章")
		}
	}
	for _, file := range add {
		result, err := tx.ExecContext(ctx, `UPDATE attachments SET post_id = ? WHERE id = ?
			AND post_id IS NULL AND received = size AND size = ? AND updated_at > ?`,
			postID, file.ID, file.Size, a.now().Add(-uploadLifetime).Unix())
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return &invalidUploadError{ID: file.ID}
		}
	}
	return nil
}

func (a *app) updateInlineImages(ctx context.Context, tx *sql.Tx, item post, images []string, fromEditor bool) error {
	// Use one bound list even for documents with many repeated references.
	ids, err := json.Marshal(images)
	if err != nil {
		return err
	}
	if fromEditor && item.PublishAt != nil && len(images) > 0 {
		// A restored version or text copied from another tab may refer to a
		// deleted or unclaimed file. Never claim an upload from its URL alone.
		// Drafts can still be saved while the author repairs the references.
		var missing string
		err := tx.QueryRowContext(ctx, `SELECT ref.value FROM json_each(?) ref WHERE NOT EXISTS (
			SELECT 1 FROM attachments f JOIN posts p ON p.id = f.post_id
			WHERE f.id = ref.value AND f.inline_image = 1 AND f.received = f.size AND p.trashed_at IS NULL
			AND (p.id = ? OR (p.publish_at <= ? AND f.in_body = 1))
		) LIMIT 1`, string(ids), item.ID, a.now().Unix()).Scan(&missing)
		switch {
		case err == nil:
			return validationError("正文图片 /images/" + missing + " 不可用。请重新上传并替换图片链接，或删除引用后再保存。")
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE attachments SET in_body = id IN (SELECT value FROM json_each(?))
		WHERE post_id = ? AND inline_image = 1`, string(ids), item.ID)
	return err
}

func (a *app) postAttachments(ctx context.Context, item post) ([]attachment, error) {
	if item.ID == 0 {
		return nil, nil
	}
	// A concurrent edit may have reverted the post to draft and added private files.
	rows, err := a.db.QueryContext(ctx, `SELECT f.id, f.name, f.size, f.inline_image FROM attachments f
		JOIN posts p ON f.post_id = p.id WHERE p.id = ? AND p.revision = ? AND p.trashed_at IS NULL AND f.received = f.size
		ORDER BY f.rowid`, item.ID, item.Revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []attachment
	for rows.Next() {
		var f attachment
		if err := rows.Scan(&f.ID, &f.Name, &f.Size, &f.Inline); err != nil {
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
		err := a.db.QueryRowContext(r.Context(), `SELECT name, size, inline_image FROM attachments WHERE id = ?
			AND post_id IS NULL AND received = size AND updated_at > ?`, id, a.now().Add(-uploadLifetime).Unix()).Scan(&f.Name, &f.Size, &f.Inline)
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
	a.serveAttachment(w, r, attachmentAccess{})
}

func (a *app) adminDownload(w http.ResponseWriter, r *http.Request) {
	a.serveAttachment(w, r, attachmentAccess{admin: true})
}

type attachmentAccess struct{ admin, inline bool }

func (a *app) serveAttachment(w http.ResponseWriter, r *http.Request, access attachmentAccess) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := r.PathValue("id")
	if !attachmentID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	query := `SELECT f.name, f.size FROM attachments f
		LEFT JOIN posts p ON f.post_id = p.id WHERE f.id = ? AND f.received = f.size
		AND p.trashed_at IS NULL`
	cutoff := a.now()
	if access.admin {
		query += " AND (p.id IS NOT NULL OR (f.post_id IS NULL AND f.updated_at > ?))"
		cutoff = cutoff.Add(-uploadLifetime)
	} else {
		query += " AND p.publish_at <= ?"
	}
	if access.inline {
		query += " AND f.inline_image = 1"
		if !access.admin {
			query += " AND f.in_body = 1"
		}
	} else if !access.admin {
		query += " AND f.inline_image = 0"
	}
	var name string
	var size int64
	err := a.db.QueryRowContext(r.Context(), query, id, cutoff.Unix()).Scan(&name, &size)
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
	if access.inline {
		kind, err := imageContentType(f)
		if err != nil || size > maxImageSize {
			http.NotFound(w, r)
			return
		}
		h.Set("Content-Type", kind)
		h.Set("Content-Disposition", "inline")
	} else {
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	h.Set("X-Content-Type-Options", "nosniff")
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
func (a *app) claimExpiredUploads(ctx context.Context) ([]string, error) {
	a.uploadMu.Lock()
	defer a.uploadMu.Unlock()
	rows, err := a.db.QueryContext(ctx, `UPDATE attachments SET updated_at = 0
		WHERE post_id IS NULL AND updated_at <= ? RETURNING id`, a.now().Add(-uploadLifetime).Unix())
	if err != nil {
		return nil, err
	}
	return sqlRowsIDs(rows)
}

func (a *app) cleanAttachments(ctx context.Context) error {
	ids, err := a.claimExpiredUploads(ctx)
	if err != nil {
		return err
	}
	var firstFailure error
	var failed int
	// Release the database between batches. Only forget files that were
	// successfully removed or already missing, so failures remain retryable.
	for batch := range slices.Chunk(ids, 128) {
		var removed []any
		for _, id := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !attachmentID.MatchString(id) {
				continue
			}
			if err := os.Remove(filepath.Join(a.attachmentDir, id)); err != nil && !errors.Is(err, os.ErrNotExist) {
				if firstFailure == nil {
					firstFailure = err
				}
				failed++
				continue
			}
			removed = append(removed, id)
		}
		if len(removed) == 0 {
			continue
		}
		query := "DELETE FROM attachments WHERE post_id IS NULL AND updated_at = 0 AND id IN (?" + strings.Repeat(",?", len(removed)-1) + ")"
		if _, err := a.db.ExecContext(ctx, query, removed...); err != nil {
			return err
		}
	}
	if firstFailure != nil {
		return fmt.Errorf("failed to remove %d attachments, first error: %w", failed, firstFailure)
	}
	return nil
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
