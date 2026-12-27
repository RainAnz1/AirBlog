package main

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func positiveID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == raw
}

func permalinkID(path string) (int64, bool) {
	raw, ok := strings.CutPrefix(path, "/p/")
	if !ok {
		return 0, false
	}
	return positiveID(raw)
}

func (a *app) followPermalink(w http.ResponseWriter, r *http.Request) {
	// The ID is permanent. Its public visibility and destination can both change.
	w.Header().Set("Cache-Control", "private, no-store")
	id, ok := permalinkID(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var slug string
	err := a.db.QueryRowContext(r.Context(),
		"SELECT slug FROM posts WHERE id = ? AND publish_at <= ? AND trashed_at IS NULL",
		id, a.now().Unix()).Scan(&slug)
	if errors.Is(err, sql.ErrNoRows) {
		a.render(w, http.StatusNotFound, "missing", view{Title: "文章未找到"})
		return
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	http.Redirect(w, r, "/posts/"+url.PathEscape(slug), http.StatusFound)
}
