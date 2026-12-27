package main

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestPostHistoryAfterV3Upgrade(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	input := postInput{Title: "Old title", Slug: "notes", Markdown: "First\r\nline"}
	item, err := a.savePost(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.ExecContext(ctx, downgradeToV3); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.ExecContext(ctx, `INSERT INTO attachments (id, post_id, name, size, received, updated_at)
		VALUES ('old', ?, 'notes.png', 4, 4, ?)`, item.ID, clock.Load()); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, a.db); err != nil {
		t.Fatal(err)
	}
	var inline int
	if err := a.db.QueryRowContext(ctx, "SELECT inline_image FROM attachments WHERE post_id = ?", item.ID).Scan(&inline); err != nil || inline != 0 {
		t.Fatalf("old attachment should remain a download: %d, %v", inline, err)
	}
	clock.Add(60)
	input.ID, input.Revision, input.Publication = item.ID, item.Revision, "publish"
	published, err := a.savePost(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	clock.Add(60)
	input.Revision, input.Publication, input.Title = published.Revision, "keep", "New title"
	// Failure after UPDATE must roll back the trigger's insert as well.
	if _, err := a.savePostWithFiles(ctx, input, nil, []string{"missing"}); err == nil {
		t.Fatal("expected attachment removal to fail")
	}
	if _, history, err := a.postHistory(ctx, item.ID); err != nil || len(history) != 0 {
		t.Fatalf("publication or failed edit added history: %+v, %v", history, err)
	}
	edited, err := a.savePost(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	old, err := a.postVersion(ctx, item.ID, published.Revision)
	if err != nil || old.ID != item.ID || old.Revision != published.Revision || old.Title != item.Title ||
		old.Slug != item.Slug || old.Markdown != item.Markdown || !old.UpdatedAt.Equal(published.UpdatedAt) {
		t.Fatalf("incorrect snapshot: %+v, %v", old, err)
	}
	change := func(action string) {
		t.Helper()
		if err := a.changeTrash(ctx, edited.ID, edited.Revision, action, edited.Slug); err != nil {
			t.Fatal(err)
		}
		edited.Revision++
	}
	change("trash")
	if _, _, err := a.postHistory(ctx, item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("trashed history list: %v", err)
	}
	if _, err := a.postVersion(ctx, item.ID, old.Revision); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("trashed version: %v", err)
	}
	change("restore")
	if _, history, err := a.postHistory(ctx, item.ID); err != nil || len(history) != 1 || history[0].Revision != old.Revision {
		t.Fatalf("restore lost or added history: %+v, %v", history, err)
	}
	change("trash")
	change("purge")
	var count int
	if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM post_history WHERE post_id = ?", item.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("purged article left %d versions: %v", count, err)
	}
}

func TestLoadVersionRequiresExplicitSave(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	ctx := t.Context()
	original, err := a.savePost(ctx, postInput{Title: "Original", Markdown: "Old </textarea> text"})
	if err != nil {
		t.Fatal(err)
	}
	current, err := a.savePost(ctx, postInput{ID: original.ID, Revision: original.Revision,
		Title: "Current", Slug: "current", Markdown: "Live", Publication: "publish"})
	if err != nil {
		t.Fatal(err)
	}
	const path = "/admin/posts/1/history"
	send(t, h, httptest.NewRequest("GET", path+"/1", nil), http.StatusSeeOther)
	admin := loginTestAdmin(t, h)
	get := func(path string, code int) string {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(admin)
		w := send(t, h, r, code)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("history must stay private")
		}
		return w.Body.String()
	}
	if page := get(path+"?q=notes", 200); !strings.Contains(page, `href="/admin/posts/1/history/1?q=notes"`) ||
		strings.Contains(page, "Old &lt;") {
		t.Fatal("expected a metadata-only version list preserving the filter")
	}
	page := get(path+"/1?q=notes", 200)
	for _, want := range []string{`name="revision" value="2"`, `value="Original"`, "Old &lt;/textarea&gt; text",
		`data-confirm="恢复这份文稿？"`, `action="/admin/posts/save?q=notes"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("loaded version is missing %q", want)
		}
	}
	get(path+"/2", 404)
	if live, err := a.publicPost(ctx, current.Slug); err != nil || live.Markdown != "Live" || live.Revision != current.Revision {
		t.Fatal("viewing history modified the published post")
	}
	form := url.Values{"id": {"1"}, "revision": {"2"}, "title": {original.Title}, "slug": {original.Slug},
		"markdown": {original.Markdown}, "publication": {"keep"}}
	send(t, h, formRequest("/admin/posts/save", form, admin), http.StatusSeeOther)
	send(t, h, formRequest("/admin/posts/save", form, admin), http.StatusConflict)
	live, err := a.publicPost(ctx, original.Slug)
	if err != nil || live.Markdown != original.Markdown || !live.PublishAt.Equal(*current.PublishAt) || live.Revision != 3 {
		t.Fatalf("restored version lost the current publication date: %+v, %v", live, err)
	}
	if old, err := a.postVersion(ctx, original.ID, 2); err != nil || old.Markdown != "Live" {
		t.Fatal("the restoration itself should be reversible")
	}
}

func TestPostHistoryKeepsTenEditsPerArticle(t *testing.T) {
	a, _ := testApp(t)
	ctx := t.Context()
	save := func(input postInput) post {
		t.Helper()
		item, err := a.savePost(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	other := save(postInput{Title: "Other", Markdown: "Unrelated"})
	save(postInput{ID: other.ID, Revision: other.Revision, Title: other.Title, Markdown: "Changed"})
	item := save(postInput{Title: "Notes", Markdown: "Original"})
	// All edits share the same timestamp. Retention must use the revision.
	for i := range 11 {
		item = save(postInput{ID: item.ID, Revision: item.Revision, Title: item.Title, Markdown: strconv.Itoa(i)})
	}
	item = save(postInput{ID: item.ID, Revision: item.Revision, Title: item.Title, Slug: "new-url", Markdown: item.Markdown})
	current, history, err := a.postHistory(ctx, item.ID)
	if err != nil || current.Revision != item.Revision || len(history) != 10 {
		t.Fatalf("expected ten previous versions, got %d: %v", len(history), err)
	}
	for i, old := range history {
		if old.ID != item.ID || old.Revision != item.Revision-int64(i)-1 || old.Title != item.Title ||
			old.Slug != "notes" || old.Markdown != "" || !old.UpdatedAt.Equal(item.UpdatedAt) {
			t.Fatalf("incorrect metadata at %d: %+v", i, old)
		}
	}
	if _, err := a.postVersion(ctx, item.ID, 2); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected oldest revisions to expire: %v", err)
	}
	if old, err := a.postVersion(ctx, other.ID, other.Revision); err != nil || old.Markdown != other.Markdown {
		t.Fatalf("another post lost its version: %+v, %v", old, err)
	}
}
