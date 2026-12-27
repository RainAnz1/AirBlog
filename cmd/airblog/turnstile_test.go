package main

import (
	"encoding/json"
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
	for _, path := range []string{"/", "/?archive=1", "/?q=Members", "/posts/members", "/p/1", "/images/unknown"} {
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
	get("/admin/security", nil, 404)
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

func TestTurnstileConfigurationIsReadOnly(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	session := loginTestAdmin(t, h)
	path := a.config.dbPath + ".turnstile.json"
	keys := turnstileKeys{testSite, testSecret, "example.com", strings.Repeat("a", 40)}
	data, err := json.Marshal(keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.turnstile.load(path); err != nil || a.turnstile.active == nil || *a.turnstile.active != keys {
		t.Fatal("could not load existing configuration")
	}
	r := httptest.NewRequest("GET", "/admin/", nil)
	r.AddCookie(session)
	if strings.Contains(send(t, h, r, 200).Body.String(), "/admin/security") {
		t.Fatal("settings link still exposed")
	}
	r = httptest.NewRequest("GET", "/admin/security", nil)
	r.AddCookie(session)
	send(t, h, r, 404)
	for _, endpoint := range []string{"prepare", "enable", "disable"} {
		send(t, h, formRequest("/admin/security/"+endpoint, nil, session), 404)
	}
	stored, err := os.ReadFile(path)
	if err != nil || string(stored) != string(data) || *a.turnstile.active != keys {
		t.Fatal("configuration changed over HTTP")
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	var invalid turnstile
	if invalid.load(path) == nil {
		t.Fatal("malformed configuration should prevent startup")
	}
}
