package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// Pair a short-lived receipt with its own redirect. Reloading a bookmarked
// URL cannot recreate a success notice, even with JavaScript disabled.
func (a *app) setTrashReceipt(w http.ResponseWriter, token, action string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: "airblog_notice_" + token, Value: action, Path: "/admin/", MaxAge: maxAge,
		HttpOnly: true, Secure: a.config.secureCookies, SameSite: http.SameSiteStrictMode,
	})
}

func (a *app) takeTrashReceipt(w http.ResponseWriter, r *http.Request) string {
	token := r.URL.Query().Get("notice")
	if r.Method != http.MethodGet || token == "" {
		return ""
	}
	receipt, err := r.Cookie("airblog_notice_" + token)
	if err != nil {
		return ""
	}
	a.setTrashReceipt(w, token, "", -1)
	return receipt.Value
}

// Every transition requires the revision shown in the library. Restoring an
// article never revives an old publication date or a cancelled schedule.
func (a *app) changeTrash(ctx context.Context, id, revision int64, action, confirmation string) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := a.now().Unix()
	var result sql.Result
	switch action {
	case "trash":
		result, err = tx.ExecContext(ctx, `UPDATE posts SET publish_at = NULL, trashed_at = ?,
			updated_at = ?, revision = revision + 1 WHERE id = ? AND revision = ? AND trashed_at IS NULL`,
			now, now, id, revision)
	case "restore":
		result, err = tx.ExecContext(ctx, `UPDATE posts SET publish_at = NULL, trashed_at = NULL,
			updated_at = ?, revision = revision + 1 WHERE id = ? AND revision = ? AND trashed_at IS NOT NULL`,
			now, id, revision)
	case "purge":
		var slug string
		err = tx.QueryRowContext(ctx, "SELECT slug FROM posts WHERE id = ? AND revision = ? AND trashed_at IS NOT NULL",
			id, revision).Scan(&slug)
		if errors.Is(err, sql.ErrNoRows) {
			return errPostChanged
		}
		if err != nil {
			return err
		}
		if confirmation != slug {
			return validationError("输入的链接别名不一致，文章仍在回收站。")
		}
		// Only the existing file collector touches disk, after this transaction commits.
		if _, err := tx.ExecContext(ctx, "UPDATE attachments SET post_id = NULL, updated_at = 0 WHERE post_id = ?", id); err != nil {
			return err
		}
		result, err = tx.ExecContext(ctx, "DELETE FROM posts WHERE id = ? AND revision = ? AND trashed_at IS NOT NULL", id, revision)
	default:
		return validationError("未知的回收站操作")
	}
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errPostChanged
	}
	return tx.Commit()
}

func (a *app) manageTrash(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if action != "trash" && action != "restore" && action != "purge" {
		http.NotFound(w, r)
		return
	}
	// ParseForm may populate a partial result even when decoding fails.
	// Never act on an incomplete or ambiguous confirmation.
	if err := r.ParseForm(); err != nil || len(r.PostForm["revision"]) != 1 || len(r.PostForm["confirm_slug"]) > 1 {
		http.Error(w, "无法读取回收站操作，请重新提交。", http.StatusBadRequest)
		return
	}
	id, idErr := strconv.ParseInt(r.PathValue("id"), 10, 64)
	revision, revErr := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if idErr != nil || revErr != nil || id < 1 || revision < 1 {
		http.Error(w, "文章 ID 或版本无效。", http.StatusBadRequest)
		return
	}
	err := a.changeTrash(r.Context(), id, revision, action, strings.TrimSpace(r.PostForm.Get("confirm_slug")))
	if err != nil {
		code, known := postError(err)
		if !known {
			a.internalError(w, err)
			return
		}
		message := err.Error()
		if errors.Is(err, errPostChanged) {
			message = "文章已经变更，本次操作未执行。请核对最新状态。"
		}
		a.postListing(w, r, code, view{Title: "文章", Section: "posts", Error: message}, false)
		return
	}
	params := a.listingParams(r, false)
	token := rand.Text()
	a.setTrashReceipt(w, token, action, 60)
	params.Set("notice", token)
	if action == "restore" {
		http.Redirect(w, r, "/admin/posts/"+strconv.FormatInt(id, 10)+querySuffix(params), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin/"+querySuffix(params), http.StatusSeeOther)
}
