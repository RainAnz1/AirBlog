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
	if _, err := a.db.ExecContext(ctx, "DROP TABLE attachments; PRAGMA user_version = 1;"); err != nil {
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
