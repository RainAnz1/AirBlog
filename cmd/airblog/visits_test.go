package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTrafficReportFiltersAndRetention(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	const ip, path = "192.0.2.1", "/posts/report"
	now := clock.Load()
	cutoff := a.now().Add(-30 * 24 * time.Hour).Unix()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.RemoteAddr = ip + ":1234"
	clock.Store(cutoff - 1)
	a.recordView(r, path)
	clock.Store(cutoff)
	a.recordView(r, path)
	for i := int64(99); i >= 0; i-- {
		clock.Store(now - i)
		a.recordView(r, path)
	}
	a.recordView(r, "/")
	r.RemoteAddr = "192.0.2.2:1234"
	a.recordView(r, path)

	stats, visits, err := a.trafficReport(ctx, ip, path)
	if err != nil || stats.Total != (counts{Views: 101, Visitors: 1}) || len(stats.Pages) != 0 || len(visits) != 100 {
		t.Fatalf("filtered report: %+v, %d details, %v", stats, len(visits), err)
	}
	for i, v := range visits {
		if v.IP != ip || v.Path != path || v.At.Unix() != now-int64(i) {
			t.Fatalf("unexpected visit at position %d: %+v", i, v)
		}
	}
	stats, _, err = a.trafficReport(ctx, ip, "")
	if err != nil || stats.Total != (counts{Views: 102, Visitors: 1}) || len(stats.Pages) != 2 ||
		stats.Pages[0].Path != path || stats.Pages[0].Views != 101 {
		t.Fatalf("IP-filtered rankings: %+v, %v", stats, err)
	}
	all, err := a.visitStats(ctx)
	if err != nil || all.Total != (counts{Views: 103, Visitors: 2}) || len(all.Pages) != 2 ||
		all.Pages[0].Path != path || all.Pages[0].counts != (counts{Views: 102, Visitors: 2}) {
		t.Fatalf("site-wide MCP statistics: %+v, %v", all, err)
	}
}

func TestTrafficFilterInput(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	cookie := loginTestAdmin(t, h)
	const path = "/posts/你好"
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "192.0.2.10:1234"
	a.recordView(r, path)
	r.RemoteAddr = "192.0.2.11:1234"
	a.recordView(r, "/")

	get := func(params url.Values, want int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://blog.example/admin/traffic?"+params.Encode(), nil)
		req.AddCookie(cookie)
		return send(t, h, req, want).Body.String()
	}
	link := "https://blog.example/posts/" + url.PathEscape("你好") + "?source=share#section"
	page := get(url.Values{"path": {link}}, http.StatusOK)
	if !strings.Contains(page, path) || !strings.Contains(page, "192.0.2.10") || strings.Contains(page, "192.0.2.11") {
		t.Fatal("encoded same-site link did not filter visits to the requested article")
	}
	encoded := strings.ToLower(url.QueryEscape(path))
	if !strings.Contains(strings.ToLower(page), `href="?ip=192.0.2.10&amp;path=`+encoded+`#visits"`) || strings.Contains(page, `href="?path=`) {
		t.Fatal("path-filtered visits should offer an additional IP filter only")
	}
	page = get(url.Values{"ip": {"192.0.2.10"}}, http.StatusOK)
	_, details, _ := strings.Cut(strings.ToLower(page), `class="records visit-records"`)
	if !strings.Contains(details, `href="?path=`+encoded+`&amp;ip=192.0.2.10#visits"`) || strings.Contains(details, `href="?ip=`) {
		t.Fatal("IP-filtered visits should offer an additional path filter only")
	}
	page = get(url.Values{"ip": {"192.0.2.10"}, "path": {path}}, http.StatusOK)
	if !strings.Contains(page, `href="?ip=192.0.2.10#visits"`) || !strings.Contains(strings.ToLower(page), `href="?path=`+encoded+`#visits"`) ||
		strings.Count(page, `href="?ip=`) != 1 || strings.Count(page, `href="?path=`) != 1 {
		t.Fatal("combined filters should offer one link per single filter")
	}
	get(url.Values{"ip": {"192.0.2.999"}}, http.StatusBadRequest)
	get(url.Values{"path": {"https://other.example/posts/hello"}}, http.StatusBadRequest)
}
