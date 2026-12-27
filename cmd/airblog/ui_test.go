package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAssetCaching(t *testing.T) {
	a, _ := testApp(t)
	handler := a.routes()
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		return send(t, handler, httptest.NewRequest("GET", path, nil), http.StatusOK)
	}
	home := get("/")
	missing := send(t, handler, httptest.NewRequest("GET", "/posts/missing", nil), http.StatusNotFound)
	for _, page := range []*httptest.ResponseRecorder{home, get("/?page=2"), missing} {
		body := page.Body.String()
		if !strings.Contains(body, assetURL("/assets/flight.webp")) || strings.Contains(body, "/assets/glass.js") {
			t.Error("empty pages should keep the illustration without loading WebGL")
		}
	}
	for _, path := range []string{"/assets/ui.js", "/style.css", "/assets/flight.webp", "/assets/icons.svg"} {
		plain := get(path)
		hash := sha256.Sum256(plain.Body.Bytes())
		versioned := fmt.Sprintf("%s?v=%x", path, hash[:10])
		if !strings.Contains(home.Body.String(), versioned) {
			t.Errorf("home missing versioned URL %s", versioned)
		}
		if !strings.Contains(get(versioned).Header().Get("Cache-Control"), "immutable") {
			t.Errorf("current asset not cacheable: %s", versioned)
		}
		for _, reply := range []*httptest.ResponseRecorder{plain, get(path + "?v=stale")} {
			if strings.Contains(reply.Header().Get("Cache-Control"), "immutable") {
				t.Errorf("invalid version cached for %s", path)
			}
		}
	}
	if strings.Contains(home.Header().Get("Cache-Control"), "immutable") || get("/admin/login").Header().Get("Cache-Control") != "no-store" {
		t.Fatal("asset caching must not apply to HTML")
	}
}

func TestArticleDiscovery(t *testing.T) {
	a, _ := testApp(t)
	handler := a.routes()
	admin := loginTestAdmin(t, handler)
	for _, input := range []postInput{
		{Title: "Go notes", Markdown: "![banner](https://example.org/cover.jpg)\n\nRead **this** [guide](/).", Publication: "publish"},
		{Title: "Go update", Markdown: "Now available.", Publication: "publish"},
		{Title: "Go draft", Markdown: "Private", Publication: "draft"},
		{Title: "Go later", Markdown: "Private", Publication: "schedule", Schedule: a.now().Add(time.Hour).Format(time.RFC3339)},
	} {
		if _, err := a.savePost(t.Context(), input); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string, cookie *http.Cookie) string {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		return send(t, handler, r, http.StatusOK).Body.String()
	}
	home := get("/", nil)
	if strings.Count(home, `href="/posts/go-update"`) != 1 || !strings.Contains(home, "最新发布") ||
		!strings.Contains(home, "Read this guide.") || !strings.Contains(home, `src="https://example.org/cover.jpg"`) ||
		!strings.Contains(home, assetURL("/assets/glass.js")) {
		t.Fatalf("feature or article extract missing: %s", home)
	}
	if page := get("/posts/go-notes", nil); !strings.Contains(page, `data-list-entry="entry-1"`) {
		t.Error("article is missing its list return target")
	}
	for _, path := range []string{"/", "/?archive=1", "/?q=go&status=draft", "/?q=GO&status=scheduled"} {
		body := get(path, nil)
		if strings.Count(body, `id="entry-1"`) != 1 || strings.Count(body, `id="entry-2"`) != 1 {
			t.Errorf("missing or duplicate article anchors at %s", path)
		}
		if strings.Contains(body, "Private") || strings.Contains(body, "Go draft") || strings.Contains(body, "Go later") ||
			!strings.Contains(body, "Go notes") || !strings.Contains(body, "Go update") {
			t.Errorf("unexpected public listing at %s", path)
		}
	}
	if body := get("/?q=notes", nil); !strings.Contains(body, "Go notes") || strings.Contains(body, "Go update") ||
		!strings.Contains(body, `class="search-results"`) || !strings.Contains(body, "Read this guide.") || strings.Contains(body, "cover.jpg") {
		t.Error("title search should show matching entries and summaries without thumbnails")
	}
	if body := get("/?archive=1&q=notes", nil); !strings.Contains(body, `name="archive" value="1"`) ||
		!strings.Contains(body, `href="/?archive=1">清除搜索`) || strings.Contains(body, "Read this guide.") {
		t.Error("archive search lost its filters or showed an excerpt")
	}
	if body := get("/?archive=1&q=missing", nil); !strings.Contains(body, "重新搜索") || strings.Contains(body, "写第一篇文章") {
		t.Error("an empty search should offer another search")
	}
	if body := get("/admin/?q=go&status=draft", admin); !strings.Contains(body, "Go draft") || strings.Contains(body, "Go notes") || strings.Contains(body, "Go later") {
		t.Error("admin filters were not combined")
	}
	for _, asset := range []string{"glass.js", "editor.js", "admin.js", "admin.css", "ui.js", "icons.svg", "airblog.svg", "flight.webp", "notebook.webp", "assistant.webp"} {
		get("/assets/"+asset, nil)
	}
}

func TestArticleContents(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	for _, source := range []struct {
		slug, body string
		show       bool
	}{
		{"short", "## First\n\n## Second", false},
		{"long", "## First\n\n## Second\n\n## &lt;script&gt;", true},
	} {
		_, err := a.savePost(t.Context(), postInput{Title: source.slug, Markdown: source.body, Publication: "publish"})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/posts/"+source.slug, nil)
		page := send(t, h, r, http.StatusOK).Body.String()
		if strings.Contains(page, `<details class="contents">`) != source.show ||
			!strings.Contains(page, `id="section-first"`) || strings.Contains(page, "<script>") {
			t.Fatalf("incorrect section navigation for %s", source.slug)
		}
		if source.show && !strings.Contains(page, `href="#section-script">&lt;script&gt;</a>`) {
			t.Fatal("heading labels must be escaped independently of the article HTML")
		}
	}
}

func TestArticleSharingRequiresPublication(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	const body = "![alt](/assets/flight.webp)\n\nRead **this** &amp; [that](/).\n\nAnother paragraph."
	for _, status := range []string{"draft", "scheduled", "published"} {
		input := postInput{Title: status, Markdown: body, Publication: "draft"}
		want := http.StatusNotFound
		switch status {
		case "scheduled":
			input.Publication = "schedule"
			input.Schedule = a.now().Add(time.Hour).Format(time.RFC3339)
		case "published":
			input.Publication = "publish"
			want = http.StatusOK
		}
		if _, err := a.savePost(t.Context(), input); err != nil {
			t.Fatal(err)
		}
		page := send(t, h, httptest.NewRequest("GET", "/posts/"+status, nil), want).Body.String()
		if status == "published" {
			if !strings.Contains(page, `property="og:title" content="published"`) ||
				!strings.Contains(page, `name="description" content="Read this &amp; that."`) {
				t.Fatal("missing plain-text sharing metadata")
			}
		} else if strings.Contains(page, "og:title") || strings.Contains(page, "Read this") {
			t.Fatal("unpublished post metadata appeared in a public response")
		}
	}
}

func TestLoginReturnsToKnownScreensOnly(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	page := send(t, h, httptest.NewRequest("GET", "/admin/posts/42?q=private", nil), http.StatusSeeOther)
	location := page.Header().Get("Location")
	if location != "/admin/login?next="+url.QueryEscape("/admin/posts/42") {
		t.Fatalf("unexpected login location %q", location)
	}
	const target = `name="next" value="/admin/posts/42"`
	if !strings.Contains(send(t, h, httptest.NewRequest("GET", location, nil), http.StatusOK).Body.String(), target) {
		t.Fatal("lost the destination on the login page")
	}
	form := url.Values{"next": {"/admin/posts/42"}, "password": {"wrong"}}
	if !strings.Contains(send(t, h, formRequest("/admin/login", form, nil), http.StatusUnauthorized).Body.String(), target) {
		t.Fatal("lost the destination after a password retry")
	}
	form.Set("password", testPassword)
	if got := send(t, h, formRequest("/admin/login", form, nil), http.StatusSeeOther).Header().Get("Location"); got != "/admin/posts/42" {
		t.Fatalf("unexpected return destination %q", got)
	}
	for _, path := range []string{"/admin/posts/42/history", "/admin/posts/42/history/3"} {
		if loginTarget(path) != path {
			t.Fatalf("lost history destination %q", path)
		}
	}
	for _, path := range []string{"//other.example", "https://other.example/", "/admin/posts/save", "/admin/logout", "/admin/agents/1/revoke",
		"/admin/posts/42/history/0", "/admin/posts/42/history/3?x=1", "/admin/posts/42/history/../logout"} {
		if got := loginTarget(path); got != "/admin/" {
			t.Fatalf("unexpected target %q for %q", got, path)
		}
	}
}

func TestEditorSaveResponse(t *testing.T) {
	a, clock := testApp(t)
	handler := a.routes()
	admin := loginTestAdmin(t, handler)
	form := url.Values{"id": {"0"}, "revision": {"0"}, "title": {" First note "}, "publication": {"keep"},
		"markdown": {"Private\r\n" + strings.Repeat("x", maxMarkdown-len("Private\n"))}}
	save := func(status int) *httptest.ResponseRecorder {
		t.Helper()
		r := formRequest("/admin/posts/save", form, admin)
		r.Header.Set("Accept", "application/json")
		return send(t, handler, r, status)
	}
	var saved struct{ ID, Revision, Title, Slug, Markdown, EditURL string }
	if err := json.Unmarshal(save(http.StatusOK).Body.Bytes(), &saved); err != nil || saved.ID != "1" ||
		saved.Revision != "1" || saved.Title != "First note" || saved.Slug != "first-note" || saved.Markdown != "" ||
		saved.EditURL != "/admin/posts/1?saved=1" {
		t.Fatalf("invalid editor response: %v", err)
	}
	form.Set("markdown", "new text")
	var problem struct {
		Error    string
		Conflict bool
	}
	if err := json.Unmarshal(save(http.StatusConflict).Body.Bytes(), &problem); err != nil || problem.Conflict || problem.Error == "" {
		t.Fatal("duplicate slug must be distinguishable from a revision conflict")
	}
	form.Set("id", saved.ID)
	form.Set("revision", saved.Revision)
	save(http.StatusOK)
	if err := json.Unmarshal(save(http.StatusConflict).Body.Bytes(), &problem); err != nil || !problem.Conflict {
		t.Fatal("stale editor was not told to review the latest version")
	}
	form.Set("revision", "2")
	form.Set("title", " ")
	save(http.StatusUnprocessableEntity)
	clock.Add(int64(sessionLife / time.Second))
	form.Set("title", "Expired session")
	if location := save(http.StatusSeeOther).Header().Get("Location"); location != "/admin/login" {
		t.Fatalf("unexpected session expiry redirect: %s", location)
	}
	item, err := a.getPost(t.Context(), 1)
	if err != nil || item.Revision != 2 || item.Status != "draft" || item.Title != "First note" || item.Markdown != "new text" {
		t.Fatalf("unexpected saved draft: %+v, %v", item, err)
	}
}

func TestAdminPostNavigation(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	admin := loginTestAdmin(t, h)
	for _, slug := range []string{"my-guide", "my-guide-2"} {
		if _, err := a.savePost(t.Context(), postInput{Title: "Article", Slug: slug, Publication: "publish"}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(target string) string {
		t.Helper()
		r := httptest.NewRequest("GET", target, nil)
		r.AddCookie(admin)
		return send(t, h, r, http.StatusOK).Body.String()
	}
	if body := get("/admin/?q=GUIDE"); !strings.Contains(body, "/posts/my-guide-2") {
		t.Fatal("admin search did not find a partial alias")
	}
	if body := get("/?q=guide"); strings.Contains(body, "/posts/my-guide") {
		t.Fatal("public search should still match titles only")
	}
	longQuery := httptest.NewRequest("GET", "/admin/?status=draft&q="+strings.Repeat("x", 151), nil)
	longQuery.AddCookie(admin)
	invalid := send(t, h, longQuery, http.StatusBadRequest).Body.String()
	if !strings.Contains(invalid, `role="alert"`) || !strings.Contains(invalid, `name="status" value="draft"`) {
		t.Fatal("invalid search should preserve the library and status filter")
	}
	link := "https://blog.example/posts/my-guide?ref=share#top"
	body := get("https://blog.example/admin/?status=published&q=" + url.QueryEscape(link))
	if !strings.Contains(body, `href="/admin/posts/1?q=%2Fposts%2Fmy-guide&amp;status=published"`) ||
		strings.Contains(body, "/posts/my-guide-2") || strings.Contains(body, "ref=share") {
		t.Fatal("article URL did not resolve to a single editable post")
	}
	const filters = "?page=3&q=guide&status=published"
	form := url.Values{"id": {"1"}, "revision": {"1"}, "title": {"Updated"}, "slug": {"my-guide"}, "publication": {"keep"}}
	saved := send(t, h, formRequest("/admin/posts/save"+filters+"&next=https://other.example", form, admin), http.StatusSeeOther)
	target := saved.Header().Get("Location")
	if target != "/admin/posts/1?page=3&q=guide&saved=1&status=published" {
		t.Fatalf("unexpected editor redirect %q", target)
	}
	editor := get(target)
	if !strings.Contains(editor, `href="/admin/?page=3&amp;q=guide&amp;status=published"`) ||
		!strings.Contains(editor, `action="/admin/posts/save?page=3&amp;q=guide&amp;status=published"`) {
		t.Fatal("editor lost the original filters or kept the saved notice in the return link")
	}
}

func TestPreviewDoesNotPublish(t *testing.T) {
	a, _ := testApp(t)
	handler := a.routes()
	request := func() *http.Request {
		return httptest.NewRequest("POST", "/admin/posts/preview", strings.NewReader("**preview**\n\n<script>blocked()</script>"))
	}
	send(t, handler, request(), http.StatusSeeOther)
	r := request()
	r.AddCookie(loginTestAdmin(t, handler))
	reply := send(t, handler, r, http.StatusOK)
	var markup string
	if err := json.Unmarshal(reply.Body.Bytes(), &markup); err != nil || !strings.Contains(markup, "<strong>preview</strong>") || strings.Contains(markup, "<script>") {
		t.Fatalf("unexpected preview %q, %v", markup, err)
	}
	items, _, err := a.listPosts(t.Context(), 1, postFilter{})
	if err != nil || len(items) != 0 {
		t.Fatalf("unexpected posts after preview: %d, %v", len(items), err)
	}
}
