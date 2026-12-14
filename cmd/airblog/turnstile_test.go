package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

type verifyTransport func(*http.Request) (*http.Response, error)

func (v verifyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return v(r) }

const testSite = "fixture-public-site"
const testSecret = "fixture-server-secret"

func mockSiteverify(t *testing.T, a *app) {
	t.Helper()
	seen := map[string]bool{}
	a.turnstile.client.Transport = verifyTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != siteVerifyURL || r.Method != "POST" || r.PostFormValue("secret") != testSecret || len(r.PostForm) != 2 {
			t.Fatal("unexpected verification request")
		}
		token := r.PostFormValue("response")
		code := 200
		body := `{"success":false,"error-codes":["timeout-or-duplicate"]}`
		if !seen[token] {
			switch token {
			case "visit", "wrong-login-action":
				body = `{"success":true,"action":"airblog_visit","hostname":"example.com"}`
			case "login", "wrong-visit-action", "wrong-password":
				body = `{"success":true,"action":"airblog_login","hostname":"example.com"}`
			case "setup":
				body = `{"success":true,"action":"airblog_setup","hostname":"example.com"}`
			case "wrong-host":
				body = `{"success":true,"action":"airblog_visit","hostname":"unrelated.example"}`
			case "invalid-json":
				body = "{"
			case "outage":
				code = 503
			case "network":
				return nil, errors.New("network unavailable")
			case "":
				t.Fatal("empty token should be rejected locally")
			}
		}
		seen[token] = true
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
}

func TestTurnstileBoundaries(t *testing.T) {
	a, clock := testApp(t)
	a.config.secureCookies = true
	a.turnstile.active = &turnstileKeys{testSite, testSecret, "example.com", strings.Repeat("a", 40)}
	mockSiteverify(t, a)
	handler := a.routes()
	_, err := a.savePost(t.Context(), postInput{Title: "Members", Slug: "members", Markdown: "protected text", Publication: "publish"})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, cookie *http.Cookie, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		return send(t, handler, req, code)
	}
	for _, path := range []string{"/", "/?archive=1", "/?q=Members", "/posts/members"} {
		w := get(path, nil, 200)
		s := w.Body.String()
		if strings.Contains(s, `href="/admin`) || strings.Contains(s, "后台登录") {
			t.Errorf("unexpected admin link on visitor challenge at %s", path)
		}
		if !strings.Contains(s, `data-action="airblog_visit"`) || strings.Contains(s, "Members") || strings.Contains(s, "protected text") || strings.Contains(s, testSecret) ||
			!strings.Contains(w.Header().Get("Cache-Control"), "no-store") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-src https://challenges.cloudflare.com") {
			t.Errorf("unexpected gated page at %s", path)
		}
	}
	stats, err := a.visitStats(t.Context())
	if err != nil || stats.Total.Views != 0 {
		t.Fatal("challenges counted as article views")
	}
	if !strings.Contains(get("/admin/login", nil, 200).Body.String(), `data-action="airblog_login"`) {
		t.Fatal("missing login widget")
	}
	get("/admin/security", nil, 303)
	get("/healthz", nil, 200)
	get("/assets/turnstile.js", nil, 200)
	get("/turnstile/verify", nil, 403)
	send(t, handler, httptest.NewRequest("POST", "/mcp", nil), 401)
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 403}, {strings.Repeat("a", 2049), 403}, {"wrong-host", 403}, {"wrong-visit-action", 403}, {"outage", 503}, {"invalid-json", 503}, {"network", 503}, {"visit", 204}, {"visit", 403}} {
		w := send(t, handler, formRequest("/turnstile/verify", url.Values{"cf-turnstile-response": {tc.token}}, nil), tc.code)
		if tc.code != 204 {
			if len(w.Result().Cookies()) != 0 {
				t.Fatal("failed token issued a cookie")
			}
			continue
		}
		pass := w.Result().Cookies()[0]
		if pass.Name != visitCookie || pass.Path != "/" || !pass.Secure || !pass.HttpOnly || pass.MaxAge != 86400 {
			t.Fatal("unexpected visit cookie")
		}
		get("/turnstile/verify", pass, 204)
		post := get("/posts/members", pass, 200)
		if !strings.Contains(post.Body.String(), "protected text") || strings.Contains(post.Header().Get("Content-Security-Policy"), "challenges.cloudflare.com") {
			t.Fatal("clearance did not load normal post")
		}
		get("/admin/", pass, 303)
		login := func(token, pw string, code int) *httptest.ResponseRecorder {
			return send(t, handler, formRequest("/admin/login", url.Values{"password": {pw}, "cf-turnstile-response": {token}}, pass), code)
		}
		login("", testPassword, 403)
		login("wrong-login-action", testPassword, 403)
		login("wrong-password", "not-the-password", 401)
		session := login("login", testPassword, 303).Result().Cookies()[0]
		get("/admin/", session, 200)
		forged := *pass
		forged.Value = "9" + pass.Value
		get("/turnstile/verify", &forged, 403)
		clock.Add(86400)
		get("/turnstile/verify", pass, 403)
	}
}

func TestTurnstileSettings(t *testing.T) {
	a, _ := testApp(t)
	mockSiteverify(t, a)
	h := a.routes()
	session := loginTestAdmin(t, h)
	path := a.turnstile.file
	keys := url.Values{"site_key": {testSite}, "secret_key": {testSecret}}
	send(t, h, formRequest("/admin/security/prepare", keys, nil), 303)
	page := send(t, h, formRequest("/admin/security/prepare", keys, session), 200)
	if strings.Contains(page.Body.String(), testSecret) || !strings.Contains(page.Body.String(), "airblog_setup") || a.turnstile.current() != nil {
		t.Fatal("setup leaked a secret or enabled too early")
	}
	form := url.Values{"setup_id": {a.turnstile.pending.id}, "cf-turnstile-response": {"setup"}}
	send(t, h, formRequest("/admin/security/enable", form, loginTestAdmin(t, h)), 409)
	send(t, h, formRequest("/admin/security/enable", form, session), 303)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("expected restricted key file")
	}
	var reloaded turnstile
	if err := reloaded.load(path); err != nil || reloaded.current().SiteKey != testSite {
		t.Fatal("configuration failed to reload")
	}
	req := httptest.NewRequest("GET", "/admin/security", nil)
	req.AddCookie(session)
	settings := send(t, h, req, 200)
	if strings.Contains(settings.Body.String(), testSecret) || strings.Contains(settings.Header().Get("Content-Security-Policy"), "challenges.cloudflare.com") {
		t.Fatal("third party or secrets on settings page")
	}
	send(t, h, formRequest("/admin/security/prepare", keys, session), 200)
	form.Set("setup_id", a.turnstile.pending.id)
	form.Set("cf-turnstile-response", "denied")
	send(t, h, formRequest("/admin/security/enable", form, session), 403)
	if *a.turnstile.current() != *reloaded.current() {
		t.Fatal("failed attempt changed active keys")
	}
	send(t, h, formRequest("/admin/security/disable", nil, nil), 303)
	send(t, h, formRequest("/admin/security/disable", nil, session), 303)
	if _, err := os.Stat(path); !os.IsNotExist(err) || a.turnstile.current() != nil {
		t.Fatal("disable did not remove settings")
	}
	loginTestAdmin(t, h)
}
