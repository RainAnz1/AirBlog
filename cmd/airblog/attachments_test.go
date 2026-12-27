package main

import (
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func beginUpload(t *testing.T, h http.Handler, cookie *http.Cookie, name string, size int64, code int) string {
	t.Helper()
	form := url.Values{"name": {name}, "size": {strconv.FormatInt(size, 10)}}
	w := send(t, h, formRequest("/admin/attachments", form, cookie), code)
	if code != http.StatusCreated {
		return ""
	}
	var upload struct {
		ID        string
		ChunkSize int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &upload); err != nil || !attachmentID.MatchString(upload.ID) || upload.ChunkSize != chunkSize {
		t.Fatalf("invalid upload response: %s", w.Body.String())
	}
	return upload.ID
}

func damageUploads(t *testing.T, a *app, missing, truncated string) {
	t.Helper()
	if err := os.Remove(filepath.Join(a.attachmentDir, missing)); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(a.attachmentDir, truncated), 2); err != nil {
		t.Fatal(err)
	}
}

func TestAttachmentPublication(t *testing.T) {
	a, clock := testApp(t)
	h := a.routes()
	session := loginTestAdmin(t, h)
	const name = "版本 1.0 & 说明.zip"
	id := beginUpload(t, h, session, name, 6, 201)
	private, public := "/admin/attachments/"+id, "/downloads/"+id
	request := func(method, path, body string, cookie *http.Cookie, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		return send(t, h, r, code)
	}
	request("POST", private+"?offset=0", "abc", nil, 303)
	request("POST", private+"?offset=0", "abc", session, 204)
	// A short body must leave the last confirmed offset available for retry.
	interrupted := httptest.NewRequest(http.MethodPost, private+"?offset=3", strings.NewReader("d"))
	interrupted.ContentLength = 3
	interrupted.AddCookie(session)
	send(t, h, interrupted, http.StatusRequestTimeout)
	request("POST", private+"?offset=0", "xyz", session, 409)
	request("POST", private+"?offset=0", "abc", session, 204)
	request("POST", private+"?offset=4", "x", session, 409)
	request("POST", private+"?offset=3", "defg", session, 409)
	request("GET", private, "", session, 404)
	request("GET", public, "", nil, 404)

	form := url.Values{"id": {"0"}, "revision": {"0"}, "title": {"Downloads"}, "add_file": {id}, "publication": {"draft"}}
	send(t, h, formRequest("/admin/posts/save", form, session), 422)
	if posts, _, err := a.listPosts(t.Context(), 1, postFilter{}); err != nil || len(posts) != 0 {
		t.Fatal("incomplete upload should roll back the post")
	}
	request("POST", private+"?offset=3", "def", session, 204)
	request("POST", private+"?offset=3", "abc", session, 409)
	request("POST", private+"?offset=3", "def", session, 204)
	request("GET", private, "", nil, 303)
	if got := request("GET", private, "", session, 200).Body.String(); got != "abcdef" {
		t.Fatalf("retry changed contents: %q", got)
	}
	form.Set("title", "")
	edit := send(t, h, formRequest("/admin/posts/save", form, session), 422)
	if !strings.Contains(edit.Body.String(), `name="add_file" value="`+id+`"`) {
		t.Fatal("lost completed attachment on validation error")
	}
	form.Set("title", "Downloads")
	send(t, h, formRequest("/admin/posts/save", form, session), 303)
	request("GET", public, "", nil, 404)
	request("POST", private+"?offset=3", "new", session, 404)
	request("DELETE", private, "", session, 204)
	item, err := a.getPost(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	input := postInput{ID: item.ID, Revision: item.Revision, Title: item.Title,
		Publication: "schedule", Schedule: a.now().Add(time.Minute).Format(time.RFC3339)}
	if _, err := a.savePost(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	request("GET", public, "", nil, 404)
	clock.Add(60)
	page := request("GET", "/posts/downloads", "", nil, 200)
	if !strings.Contains(page.Body.String(), public) || !strings.Contains(page.Body.String(), "版本 1.0 &amp; 说明.zip") {
		t.Fatal("reader missing attachment")
	}
	w := request("GET", public, "", nil, 200)
	disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] != name ||
		w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(w.Header().Get("Cache-Control"), "no-store") || w.Body.String() != "abcdef" {
		t.Fatal("incorrect file response or name")
	}
	r := httptest.NewRequest("GET", public, nil)
	r.Header.Set("Range", "bytes=2-4")
	if got := send(t, h, r, 206).Body.String(); got != "cde" {
		t.Fatal("invalid download range")
	}
	input.Publication = "draft"
	if _, err := a.savePostWithFiles(t.Context(), input, nil, []string{id}); err != errPostChanged {
		t.Fatal("stale edit changed attachment")
	}
	request("GET", public, "", nil, 200)
	input.Revision++
	if _, err := a.savePost(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	request("GET", public, "", nil, 404)
	if files, err := a.postAttachments(t.Context(), item); err != nil || len(files) != 0 {
		t.Fatal("stale article included attachments from another revision")
	}
	input.Revision++
	if _, err := a.savePostWithFiles(t.Context(), input, nil, []string{id}); err != nil {
		t.Fatal(err)
	}
	request("GET", private, "", session, 404)
	if err := a.cleanAttachments(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.attachmentDir, id)); !os.IsNotExist(err) {
		t.Fatal("removed file not collected")
	}
}

func TestUpgradeAttachmentSchema(t *testing.T) {
	a, _ := testApp(t)
	ctx := t.Context()
	item, err := a.savePost(ctx, postInput{Title: "Existing", Markdown: "before", Publication: "publish"})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the previous schema in this test's disposable database.
	if _, err := a.db.ExecContext(ctx, `DROP TABLE attachments; DROP INDEX posts_trashed_at;
		ALTER TABLE posts DROP COLUMN trashed_at; DROP TABLE post_sequence; PRAGMA user_version = 1;`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, a.db); err != nil {
		t.Fatal(err)
	}
	saved, err := a.publicPost(ctx, item.Slug)
	if err != nil || saved.Markdown != item.Markdown || saved.Revision != item.Revision {
		t.Fatal("migration changed the post")
	}
	if files, err := a.postAttachments(ctx, saved); err != nil || len(files) != 0 {
		t.Fatal("expected empty attachments after upgrade")
	}
}

func TestAttachmentLimitsAndAccess(t *testing.T) {
	a, clock := testApp(t)
	h := a.routes()
	cookie := loginTestAdmin(t, h)
	beginUpload(t, h, nil, "file", 1, 303)
	for _, name := range []string{"../hidden", "a\\b", "bad\nname", ".", "a\u202ex"} {
		beginUpload(t, h, cookie, name, 1, 400)
	}
	beginUpload(t, h, cookie, "empty", 0, 400)
	beginUpload(t, h, cookie, "too-big", (500<<20)+1, 413)
	large := beginUpload(t, h, cookie, "max", 500<<20, 201)
	write := func(id, body string, code int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/admin/attachments/"+id+"?offset=0", strings.NewReader(body))
		r.AddCookie(cookie)
		send(t, h, r, code)
	}
	write(large, strings.Repeat("z", chunkSize+1), 400)
	write(large, "part", 204)
	missing := beginUpload(t, h, cookie, "missing", 8, 201)
	truncated := beginUpload(t, h, cookie, "truncated", 8, 201)
	write(missing, "part", 204)
	write(truncated, "part", 204)
	damageUploads(t, a, missing, truncated)
	for _, id := range []string{missing, truncated} {
		r := httptest.NewRequest("POST", "/admin/attachments/"+id+"?offset=4", strings.NewReader("next"))
		r.AddCookie(cookie)
		send(t, h, r, http.StatusConflict)
	}
	var ids []string
	for _, name := range []string{"one.html", "two.zip"} {
		id := beginUpload(t, h, cookie, name, 4, 201)
		write(id, "data", 204)
		ids = append(ids, id)
	}
	item, err := a.savePostWithFiles(t.Context(), postInput{Title: "Two", Publication: "publish"}, ids, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.savePostWithFiles(t.Context(), postInput{Title: "Other"}, ids, nil); err == nil {
		t.Fatal("another post claimed a bound file")
	}
	clock.Add(int64(uploadLifetime/time.Second) + 1)
	if err := a.cleanAttachments(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.attachmentDir, large)); !os.IsNotExist(err) {
		t.Fatal("abandoned upload not collected")
	}
	if files, err := a.postAttachments(t.Context(), item); err != nil || len(files) != 2 {
		t.Fatal("lost bound attachments")
	}
	a.turnstile.active = &turnstileKeys{testSite, testSecret, "example.com", strings.Repeat("a", 40)}
	for _, id := range ids {
		r := httptest.NewRequest("GET", "/downloads/"+id, nil)
		page := send(t, h, r, 200)
		if !strings.Contains(page.Body.String(), `data-action="airblog_visit"`) || page.Header().Get("Content-Disposition") != "" {
			t.Fatal("download did not require a visit")
		}
		w := httptest.NewRecorder()
		a.allowVisit(w, a.turnstile.active)
		r.AddCookie(w.Result().Cookies()[0])
		if got := send(t, h, r, 200).Body.String(); got != "data" {
			t.Fatal("verified download failed")
		}
	}
}

func TestExpiredUploadRecovery(t *testing.T) {
	a, clock := testApp(t)
	h := a.routes()
	cookie := loginTestAdmin(t, h)
	upload := func(name string) string {
		t.Helper()
		id := beginUpload(t, h, cookie, name, 4, http.StatusCreated)
		r := httptest.NewRequest("POST", "/admin/attachments/"+id+"?offset=0", strings.NewReader("data"))
		r.AddCookie(cookie)
		send(t, h, r, http.StatusNoContent)
		return id
	}
	original := upload("original.zip")
	item, err := a.savePostWithFiles(t.Context(), postInput{Title: "Notes", Publication: "publish"}, []string{original}, nil)
	if err != nil {
		t.Fatal(err)
	}
	expired := upload("notes.zip")
	clock.Add(int64(uploadLifetime / time.Second))
	cookie = loginTestAdmin(t, h)
	fresh := upload("extra.zip")
	missing, truncated := upload("missing.zip"), upload("truncated.zip")
	damageUploads(t, a, missing, truncated)
	form := url.Values{
		"id": {strconv.FormatInt(item.ID, 10)}, "revision": {strconv.FormatInt(item.Revision, 10)},
		"title": {"Updated"}, "remove_file": {original}, "publication": {"keep"},
	}
	for _, invalid := range []string{expired, missing, truncated} {
		form["add_file"] = []string{fresh, invalid}
		r := formRequest("/admin/posts/save", form, cookie)
		r.Header.Set("Accept", "application/json")
		reply := send(t, h, r, http.StatusUnprocessableEntity)
		var problem struct{ UploadID, Error string }
		if err := json.Unmarshal(reply.Body.Bytes(), &problem); err != nil || problem.UploadID != invalid || problem.Error == "" {
			t.Fatalf("expected invalid upload ID %s: %s", invalid, reply.Body.String())
		}
		// The failed edit must not change the article, remove the original or claim the valid upload.
		saved, err := a.publicPost(t.Context(), item.Slug)
		if err != nil || saved.Revision != item.Revision || saved.Title != item.Title {
			t.Fatalf("failed edit changed published article: %+v, %v", saved, err)
		}
		send(t, h, httptest.NewRequest("GET", "/downloads/"+original, nil), http.StatusOK)
		send(t, h, httptest.NewRequest("GET", "/downloads/"+fresh, nil), http.StatusNotFound)
	}

	form.Del("remove_file")
	replacement := upload("notes.zip")
	form["add_file"] = []string{fresh, replacement}
	send(t, h, formRequest("/admin/posts/save", form, cookie), http.StatusSeeOther)
	for _, id := range []string{original, fresh, replacement} {
		send(t, h, httptest.NewRequest("GET", "/downloads/"+id, nil), http.StatusOK)
	}
	send(t, h, httptest.NewRequest("GET", "/downloads/"+expired, nil), http.StatusNotFound)
}

func TestCleanupRetriesOnlyFailedFiles(t *testing.T) {
	a, _ := testApp(t)
	ctx := t.Context()
	// A nonempty directory makes removal fail even when the test runs as root.
	id := strings.Repeat("A", 26)
	blocker := filepath.Join(a.attachmentDir, id, "child")
	if err := os.MkdirAll(blocker, 0700); err != nil {
		t.Fatal(err)
	}
	// Enough cancelled uploads for more than one batch. All other files
	// are already absent, as after an interruption before database cleanup.
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := range 130 {
		_, err := tx.ExecContext(ctx, "INSERT INTO attachments (id, name, size, updated_at) VALUES (?, 'file', 1, 0)",
			id[:24]+string(rune('A'+i/26))+string(rune('A'+i%26)))
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := a.cleanAttachments(ctx); err == nil {
		t.Fatal("expected a deletion failure")
	}
	var remaining int
	if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM attachments").Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("only the failed deletion should remain, got %d: %v", remaining, err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := a.cleanAttachments(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM attachments").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("retry left %d attachments: %v", remaining, err)
	}
}
