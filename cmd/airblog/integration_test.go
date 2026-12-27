package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const testPassword = "local-test-passphrase"

func testApp(t *testing.T) (*app, *atomic.Int64) {
	t.Helper()
	a, err := openApp(t.Context(), config{dbPath: filepath.Join(t.TempDir(), "airblog.sqlite3"),
		password: testPassword, timezone: "Asia/Shanghai"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	var clock atomic.Int64
	clock.Store(time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC).Unix())
	a.now = func() time.Time { return time.Unix(clock.Load(), 0).UTC() }
	return a, &clock
}

func send(t *testing.T, handler http.Handler, r *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s returned %d, want %d\n%.700s", r.Method, r.URL, w.Code, want, w.Body.String())
	}
	return w
}

func formRequest(path string, values url.Values, cookie *http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	return r
}

func loginTestAdmin(t *testing.T, handler http.Handler) *http.Cookie {
	t.Helper()
	w := send(t, handler, formRequest("/admin/login", url.Values{"password": {testPassword}}, nil), http.StatusSeeOther)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("missing protected admin cookie")
	}
	return cookies[0]
}

func TestWebPublishingAndTraffic(t *testing.T) {
	a, clock := testApp(t)
	handler := a.routes()
	send(t, handler, httptest.NewRequest(http.MethodGet, "/admin/", nil), http.StatusSeeOther)
	cookie := loginTestAdmin(t, handler)
	var upload bytes.Buffer
	multipartWriter := multipart.NewWriter(&upload)
	file, err := multipartWriter.CreateFormFile("file", "opening-note.md")
	if err != nil {
		t.Fatal(err)
	}
	const body = "**第一篇**\n\n<script>blocked()</script>\n\n[unsafe](javascript:alert(1))"
	if _, err := io.WriteString(file, "---\ntitle: 开场白\nslug: opening-note\n---\n# 开场白\n\n"+body); err != nil {
		t.Fatal(err)
	}
	if err := multipartWriter.Close(); err != nil {
		t.Fatal(err)
	}
	importRequest := httptest.NewRequest(http.MethodPost, "/admin/posts/import", &upload)
	importRequest.Header.Set("Content-Type", multipartWriter.FormDataContentType())
	importRequest.AddCookie(cookie)
	parsed := send(t, handler, importRequest, http.StatusOK).Body.String()
	if !strings.Contains(parsed, `value="开场白"`) || !strings.Contains(parsed, `value="opening-note"`) {
		t.Fatal("import did not populate the editor")
	}
	form := url.Values{"id": {"0"}, "revision": {"0"}, "title": {"开场白"}, "slug": {"opening-note"},
		"markdown": {body}, "publication": {"schedule"}, "schedule": {"2026-12-14T16:01"}}
	csrf := formRequest("/admin/posts/save", form, cookie)
	csrf.Header.Set("Sec-Fetch-Site", "cross-site")
	send(t, handler, csrf, http.StatusForbidden)
	saved := send(t, handler, formRequest("/admin/posts/save", form, cookie), http.StatusSeeOther)
	editPath := saved.Header().Get("Location")
	edit := httptest.NewRequest(http.MethodGet, editPath, nil)
	edit.AddCookie(cookie)
	if !strings.Contains(send(t, handler, edit, http.StatusOK).Body.String(), "定时发布") {
		t.Fatal("scheduled post not shown in editor")
	}
	const path = "/posts/opening-note"
	send(t, handler, httptest.NewRequest(http.MethodGet, path, nil), http.StatusNotFound)
	clock.Add(60)
	public := httptest.NewRequest(http.MethodGet, path, nil)
	public.Header.Set("X-Forwarded-For", "203.0.113.5")
	page := send(t, handler, public, http.StatusOK).Body.String()
	if !strings.Contains(page, "<strong>第一篇</strong>") || strings.Contains(page, "<script>") || strings.Contains(page, "javascript:") {
		t.Fatal("Markdown render did not apply safe formatting")
	}
	send(t, handler, httptest.NewRequest(http.MethodGet, path, nil), http.StatusOK)
	send(t, handler, httptest.NewRequest(http.MethodHead, path, nil), http.StatusOK)
	stats, err := a.visitStats(t.Context())
	if err != nil || stats.Total != (counts{Views: 2, Visitors: 1}) {
		t.Fatalf("view counts: %+v, %v", stats.Total, err)
	}
	traffic := httptest.NewRequest(http.MethodGet, "/admin/traffic?ip=192.0.2.1", nil)
	traffic.AddCookie(cookie)
	page = send(t, handler, traffic, http.StatusOK).Body.String()
	if !strings.Contains(page, path) || strings.Contains(page, "203.0.113.5") {
		t.Fatal("traffic detail did not respect the peer address")
	}
	form.Set("id", "1")
	form.Set("revision", "1")
	form.Set("publication", "draft")
	send(t, handler, formRequest("/admin/posts/save", form, cookie), http.StatusSeeOther)
	send(t, handler, formRequest("/admin/posts/save", form, cookie), http.StatusConflict)
	send(t, handler, httptest.NewRequest(http.MethodGet, path, nil), http.StatusNotFound)
}

type bearerTransport string

func (token bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	request := r.Clone(r.Context())
	request.Header.Set("Authorization", "Bearer "+string(token))
	return http.DefaultTransport.RoundTrip(request)
}

func connectMCP(t *testing.T, ctx context.Context, endpoint, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "airblog-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint,
		HTTPClient: &http.Client{Transport: bearerTransport(token)}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestMCPAgentPermissionsAndPublishing(t *testing.T) {
	a, _ := testApp(t)
	handler := a.routes()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	send(t, handler, httptest.NewRequest(http.MethodPost, "/mcp", nil), http.StatusUnauthorized)
	readToken, err := a.createAgent(ctx, "Reader", "read")
	if err != nil {
		t.Fatal(err)
	}
	writeToken, err := a.createAgent(ctx, "Editor", "write")
	if err != nil {
		t.Fatal(err)
	}
	readonly := connectMCP(t, ctx, server.URL+"/mcp", readToken.Token)
	tools, err := readonly.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 3 {
		t.Fatalf("read-only tools: %+v, %v", tools, err)
	}
	result, err := readonly.CallTool(ctx, &mcp.CallToolParams{Name: "save_post", Arguments: map[string]any{}})
	if err == nil && !result.IsError {
		t.Fatal("read-only agent accessed a write tool")
	}
	writer := connectMCP(t, ctx, server.URL+"/mcp", writeToken.Token)
	result, err = writer.CallTool(ctx, &mcp.CallToolParams{Name: "import_markdown", Arguments: mcpImport{
		Filename: "agent-note.md", Markdown: "# Agent note\n\nHello from MCP.",
	}})
	if err != nil || result.IsError {
		t.Fatalf("MCP import: %+v, %v", result, err)
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var created post
	if err := json.Unmarshal(encoded, &created); err != nil || created.Status != "draft" || created.ID == 0 {
		t.Fatalf("invalid draft result: %s, %v", encoded, err)
	}
	result, err = writer.CallTool(ctx, &mcp.CallToolParams{Name: "set_publication", Arguments: mcpPublication{
		ID: created.ID, Revision: created.Revision, Action: "publish",
	}})
	if err != nil || result.IsError {
		t.Fatalf("MCP publish: %+v, %v", result, err)
	}
	send(t, handler, httptest.NewRequest(http.MethodGet, "/posts/agent-note", nil), http.StatusOK)
	published, err := a.getPost(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	edit := postInput{ID: published.ID, Revision: published.Revision, Title: "Renamed note", Markdown: "Edited from MCP."}
	result, err = writer.CallTool(ctx, &mcp.CallToolParams{Name: "save_post", Arguments: edit})
	if err != nil || result.IsError {
		t.Fatalf("MCP edit without slug: %+v, %v", result, err)
	}
	result, err = writer.CallTool(ctx, &mcp.CallToolParams{Name: "set_publication", Arguments: mcpPublication{
		ID: published.ID, Revision: published.Revision, Action: "draft",
	}})
	if err != nil || !result.IsError {
		t.Fatalf("expected a stale revision error: %+v, %v", result, err)
	}
	current, err := a.publicPost(ctx, "agent-note")
	if err != nil || current.ID != published.ID || current.Revision != published.Revision+1 ||
		current.Title != edit.Title || current.Markdown != edit.Markdown {
		t.Fatalf("edited post at original URL: %+v, %v", current, err)
	}
	if old, err := a.postVersion(ctx, published.ID, published.Revision); err != nil || old.Markdown != published.Markdown {
		t.Fatalf("missing history after MCP edit: %+v, %v", old, err)
	}
	if _, err := a.savePost(ctx, postInput{Title: "Draft copy", Slug: "agent-note-copy"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		input mcpPage
		want  []string
	}{
		{mcpPage{Page: 1}, []string{"agent-note-copy", "agent-note"}},
		{mcpPage{Page: 2}, nil},
		{mcpPage{Query: "  Renamed  "}, []string{"agent-note"}},
		{mcpPage{Query: "agent", Status: "draft"}, []string{"agent-note-copy"}},
		{mcpPage{Query: "/posts/agent-note"}, []string{"agent-note"}},
		{mcpPage{Query: "/p/1"}, []string{"agent-note"}},
		{mcpPage{Query: "/p/1", Status: "draft"}, nil},
		{mcpPage{Query: " " + strings.Repeat("文", 150) + " "}, nil},
	} {
		result, err := readonly.CallTool(ctx, &mcp.CallToolParams{Name: "list_posts", Arguments: tc.input})
		if err != nil || result.IsError {
			t.Fatalf("list_posts(%+v): %+v, %v", tc.input, result, err)
		}
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var listed mcpPosts
		if err := json.Unmarshal(raw, &listed); err != nil || len(listed.Posts) != len(tc.want) {
			t.Fatalf("unexpected list_posts(%+v) result: %s, %v", tc.input, raw, err)
		}
		for i, slug := range tc.want {
			if listed.Posts[i].Slug != slug {
				t.Fatalf("list_posts(%+v) returned %q, want %q", tc.input, listed.Posts[i].Slug, slug)
			}
		}
	}
	for _, input := range []mcpPage{{Status: "private"}, {Query: strings.Repeat("文", 151)}} {
		result, err := readonly.CallTool(ctx, &mcp.CallToolParams{Name: "list_posts", Arguments: input})
		if err != nil || !result.IsError {
			t.Fatalf("expected invalid list_posts filters to be rejected: %+v, %v", result, err)
		}
	}
	cookie := loginTestAdmin(t, handler)
	send(t, handler, formRequest("/admin/agents/2/revoke", nil, cookie), http.StatusSeeOther)
	revoked := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	revoked.Header.Set("Authorization", "Bearer "+writeToken.Token)
	send(t, handler, revoked, http.StatusUnauthorized)
}

func TestScheduledOrderAndArchive(t *testing.T) {
	a, _ := testApp(t)
	ctx := t.Context()
	soon := a.now().Add(time.Hour).Format(time.RFC3339)
	later := a.now().Add(2 * time.Hour).Format(time.RFC3339)
	for _, input := range []postInput{
		{Title: "Live", Markdown: "Excerpt", Publication: "publish"},
		{Title: "First", Publication: "schedule", Schedule: soon},
		{Title: "Last", Publication: "schedule", Schedule: later},
		{Title: "Second", Publication: "schedule", Schedule: soon},
	} {
		if _, err := a.savePost(ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	queue, _, err := a.listPosts(ctx, 1, postFilter{Status: "scheduled"})
	if err != nil || len(queue) != 3 || queue[0].Title != "First" || queue[1].Title != "Second" || queue[2].Title != "Last" {
		t.Fatalf("scheduled order: %+v, %v", queue, err)
	}
	archive, _, err := a.listPosts(ctx, 1, postFilter{Public: true, Archive: true})
	if err != nil || len(archive) != 1 || archive[0].Title != "Live" || archive[0].Markdown != "" {
		t.Fatalf("archive should contain only published metadata: %+v, %v", archive, err)
	}
	home, _, err := a.listPosts(ctx, 1, postFilter{Public: true})
	if err != nil || len(home) != 1 || home[0].Markdown != "Excerpt" {
		t.Fatalf("public listing should still include excerpts: %+v, %v", home, err)
	}
}

func TestTrustedProxyChain(t *testing.T) {
	a, _ := testApp(t)
	a.config.trustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("10.0.0.0/24")}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("X-Forwarded-For", "192.0.2.99, 203.0.113.7, 10.0.0.2")
	if got := a.clientIP(r); got != "203.0.113.7" {
		t.Fatalf("client IP = %q", got)
	}
}
