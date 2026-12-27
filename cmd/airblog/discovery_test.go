package main

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSiteIdentity(t *testing.T) {
	for _, origin := range []string{"relative", "//blog.example", "http://", "ftp://blog.example",
		"https://user@blog.example", "https://blog.example/news", "https://blog.example/?q=a", "https://blog.example/#top",
		"https://blog.example:", "http://blog.example:65536", "https://blog.example:0"} {
		cfg := config{siteURL: origin}
		if err := cfg.normalizeSite(); err == nil {
			t.Errorf("accepted invalid site URL %q", origin)
		}
	}
	a, _ := testApp(t)
	if a.config.siteName != "AirBlog" || a.discoveryEnabled() {
		t.Fatal("unexpected site defaults")
	}
	a.config.siteName, a.config.siteDescription = "  旧书 & 旅行 ", " Notes <2026> "
	a.config.siteURL = "https://blog.example:8443/"
	if err := a.config.normalizeSite(); err != nil {
		t.Fatal(err)
	}
	if path, ok := a.blogPath("https://blog.example:8443/posts/one?ref=share#intro", "mirror.example"); !ok || path != "/posts/one" {
		t.Fatal("the dashboard should recognize a link copied from the configured public site")
	}
	if _, err := a.savePost(t.Context(), postInput{Title: "One", Publication: "publish"}); err != nil {
		t.Fatal(err)
	}
	h := a.routes()
	get := func(path string) string {
		t.Helper()
		return send(t, h, httptest.NewRequest("GET", "https://mirror.example"+path, nil), http.StatusOK).Body.String()
	}
	home := get("/")
	if !strings.Contains(home, "<title>旧书 &amp; 旅行</title>") || !strings.Contains(home, "Notes &lt;2026&gt;") ||
		!strings.Contains(home, `href="/feed.xml"`) || !strings.Contains(home, `rel="canonical" href="https://blog.example:8443/"`) {
		t.Fatal("missing site identity, canonical home or subscription link")
	}
	if page := get("/posts/one"); !strings.Contains(page, `rel="canonical" href="https://blog.example:8443/posts/one"`) ||
		!strings.Contains(page, `href="/admin/posts/1"`) || strings.Contains(page, "mirror.example") {
		t.Fatal("article links should point to the configured site and the matching editor")
	}
	if strings.Contains(get("/?q=one"), `rel="canonical"`) || strings.Contains(get("/admin/login"), "/feed.xml") {
		t.Fatal("search results and login pages should not impersonate the homepage")
	}
}

func TestPublicDiscovery(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	const base = "https://blog.example"
	a.config.siteURL, a.config.siteName, a.config.siteDescription = base, "笔记 & 随想", "阅读 <记录>"
	h := a.routes()
	get := func(path string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return send(t, h, httptest.NewRequest("GET", "https://other.example"+path, nil), status)
	}
	for _, path := range []string{"/feed.xml", "/sitemap.xml", "/robots.txt"} {
		a.config.siteURL = ""
		get(path, http.StatusNotFound)
		a.config.siteURL = base
		a.turnstile.active = &turnstileKeys{}
		get(path, http.StatusNotFound)
		a.turnstile.active = nil
	}
	if got := get("/robots.txt", http.StatusOK).Body.String(); got != "Sitemap: "+base+"/sitemap.xml\n" {
		t.Fatalf("unexpected sitemap location: %q", got)
	}

	live, err := a.savePost(ctx, postInput{Title: "甲 & 乙", Slug: "中文", Markdown: "**重点** &amp; 说明 `<h1>`", Publication: "publish"})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []postInput{
		{Title: "Draft"},
		{Title: "Later", Publication: "schedule", Schedule: a.now().Add(time.Minute).Format(time.RFC3339)},
		{Title: "Removed", Publication: "publish"},
	} {
		if _, err := a.savePost(ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.db.ExecContext(ctx, "UPDATE posts SET trashed_at = ? WHERE slug = 'removed'", a.now().Unix()); err != nil {
		t.Fatal(err)
	}
	link := base + "/posts/" + url.PathEscape(live.Slug)
	rss := get("/feed.xml", http.StatusOK)
	var feed rssFeed
	if err := xml.Unmarshal(rss.Body.Bytes(), &feed); err != nil || feed.Version != "2.0" || len(feed.Items) != 1 ||
		feed.Title != a.config.siteName || feed.Description != a.config.siteDescription || feed.Link != base+"/" {
		t.Fatalf("unexpected RSS channel: %+v, %v", feed, err)
	}
	item := feed.Items[0]
	if item.Title != live.Title || item.Link != link || item.Description != "重点 &amp; 说明 &lt;h1&gt;" ||
		item.PubDate != live.PublishAt.Format(time.RFC1123Z) || item.GUID.Value != base+"/#post-"+strconv.FormatInt(live.ID, 10) ||
		!strings.Contains(rss.Body.String(), `isPermaLink="false"`) {
		t.Fatalf("unexpected RSS item: %+v", item)
	}
	mapping := get("/sitemap.xml", http.StatusOK)
	var set sitemapSet
	if err := xml.Unmarshal(mapping.Body.Bytes(), &set); err != nil || len(set.URLs) != 2 ||
		set.URLs[0].Location != base+"/" || set.URLs[1].Location != link {
		t.Fatalf("unexpected sitemap: %+v, %v", set, err)
	}
	for path, response := range map[string]*httptest.ResponseRecorder{"/feed.xml": rss, "/sitemap.xml": mapping} {
		tag := response.Header().Get("ETag")
		if tag == "" || response.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("missing revalidation headers on %s", path)
		}
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("If-None-Match", tag)
		send(t, h, r, http.StatusNotModified)
	}
	clock.Add(60)
	for _, path := range []string{"/feed.xml", "/sitemap.xml"} {
		if !strings.Contains(get(path, http.StatusOK).Body.String(), base+"/posts/later") {
			t.Fatalf("scheduled post missing from %s", path)
		}
	}
	if stats, err := a.visitStats(ctx); err != nil || stats.Total.Views != 0 {
		t.Fatalf("discovery requests counted as views: %+v, %v", stats.Total, err)
	}
}

func TestDiscoveryPagination(t *testing.T) {
	a, _ := testApp(t)
	a.config.siteURL, a.config.siteName = "https://blog.example", "Notes"
	_, err := a.db.ExecContext(t.Context(), `WITH RECURSIVE nums(n) AS (
		VALUES(1) UNION ALL SELECT n+1 FROM nums WHERE n < ?
	) INSERT INTO posts (title, slug, markdown, publish_at, updated_at)
	SELECT 'Note', 'note-' || n, '', ?, ? FROM nums`, sitemapPageSize+1, a.now().Unix(), a.now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	h := a.routes()
	read := func(path string, dst any) {
		t.Helper()
		w := send(t, h, httptest.NewRequest("GET", path, nil), http.StatusOK)
		if err := xml.Unmarshal(w.Body.Bytes(), dst); err != nil {
			t.Fatal(err)
		}
	}
	var feed rssFeed
	read("/feed.xml", &feed)
	if len(feed.Items) != 20 || feed.Description != feed.Title || !strings.HasSuffix(feed.Items[0].Link, "/note-"+strconv.Itoa(sitemapPageSize+1)) {
		t.Fatal("RSS should include the newest 20 posts and fall back to the site name")
	}
	var index sitemapIndex
	read("/sitemap.xml", &index)
	if len(index.Maps) != 2 {
		t.Fatalf("unexpected sitemap index: %+v", index)
	}
	var first, last sitemapSet
	read(index.Maps[0].Location, &first)
	read(index.Maps[1].Location, &last)
	if len(first.URLs) != sitemapPageSize+1 || len(last.URLs) != 1 || last.URLs[0].Location != feed.Items[0].Link {
		t.Fatal("sitemap pages should include the home page once and all published posts")
	}
}
