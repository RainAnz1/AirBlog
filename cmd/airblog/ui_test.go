package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
		!strings.Contains(home, "Read this guide.") || !strings.Contains(home, `src="https://example.org/cover.jpg"`) {
		t.Fatalf("feature or article extract missing: %s", home)
	}
	for _, path := range []string{"/", "/?archive=1", "/?q=go&status=draft", "/?q=GO&status=scheduled"} {
		body := get(path, nil)
		if strings.Contains(body, "Private") || strings.Contains(body, "Go draft") || strings.Contains(body, "Go later") ||
			!strings.Contains(body, "Go notes") || !strings.Contains(body, "Go update") {
			t.Errorf("unexpected public listing at %s", path)
		}
	}
	if body := get("/?q=notes", nil); !strings.Contains(body, "Go notes") || strings.Contains(body, "Go update") {
		t.Error("title search did not narrow the list")
	}
	if body := get("/admin/?q=go&status=draft", admin); !strings.Contains(body, "Go draft") || strings.Contains(body, "Go notes") || strings.Contains(body, "Go later") {
		t.Error("admin filters were not combined")
	}
	for _, asset := range []string{"glass.js", "editor.js", "admin.js", "admin.css", "ui.js", "icons.svg", "airblog.svg", "flight.webp", "notebook.webp", "assistant.webp"} {
		get("/assets/"+asset, nil)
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
