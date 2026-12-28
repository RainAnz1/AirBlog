package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPermalinkFollowsCurrentPublicPost(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	a.config.siteURL = "https://blog.example"
	h := a.routes()
	get := func(path string, code int) *httptest.ResponseRecorder {
		t.Helper()
		return send(t, h, httptest.NewRequest(http.MethodGet, path, nil), code)
	}
	input := postInput{Title: "Private", Slug: "first"}
	item, err := a.savePost(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/p/1", "/p/0", "/p/01", "/p/+1", "/p/9223372036854775808"} {
		w := get(path, 404)
		if w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), "Private") {
			t.Fatal("unavailable permalink disclosed a target")
		}
	}
	input.ID, input.Revision = item.ID, item.Revision
	input.Publication, input.Schedule = "schedule", a.now().Add(time.Minute).Format(time.RFC3339)
	item, err = a.savePost(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	get("/p/1", 404)
	clock.Add(60)
	w := get("/p/1?source=share", http.StatusFound)
	if w.Header().Get("Location") != "/posts/first" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("unexpected redirect: %v", w.Header())
	}
	input.Revision, input.Slug, input.Publication = item.Revision, "新别名", "keep"
	item, err = a.savePost(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	target := get("/p/1", http.StatusFound).Header().Get("Location")
	if target != "/posts/"+url.PathEscape(item.Slug) {
		t.Fatalf("stale destination %q", target)
	}
	page := get(target, 200).Body.String()
	if !strings.Contains(page, `data-permalink="https://blog.example/p/1"`) ||
		!strings.Contains(page, `rel="canonical" href="https://blog.example`+target+`"`) {
		t.Fatal("sharing URL or canonical link is incorrect")
	}
	if stats, err := a.visitStats(ctx); err != nil || stats.Total.Views != 1 {
		t.Fatalf("redirects should not count as views: %+v, %v", stats, err)
	}
	admin := loginTestAdmin(t, h)
	search := func(path string) string {
		r := httptest.NewRequest("GET", path+url.QueryEscape("https://blog.example/p/1?ref=share"), nil)
		r.AddCookie(admin)
		return send(t, h, r, 200).Body.String()
	}
	if !strings.Contains(search("/admin/?q="), "Private") || !strings.Contains(search("/admin/traffic?path="), "/posts/新别名") {
		t.Fatal("admin filters did not recognize the public sharing URL")
	}
	for _, action := range []string{"trash", "restore", "trash", "purge"} {
		if err := a.changeTrash(ctx, item.ID, item.Revision, action, item.Slug); err != nil {
			t.Fatal(err)
		}
		item.Revision++
		get("/p/1", 404)
	}
	if _, err := a.savePost(ctx, postInput{Title: "Replacement", Slug: item.Slug, Publication: "publish"}); err != nil {
		t.Fatal(err)
	}
	get("/p/1", 404)
}
