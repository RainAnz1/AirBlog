package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestAgentReceipt(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	cookie := loginTestAdmin(t, h)
	bad := httptest.NewRequest(http.MethodPost, "/admin/agents", strings.NewReader("name=Writer&permission=write&invalid=%"))
	bad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	bad.AddCookie(cookie)
	send(t, h, bad, http.StatusUnprocessableEntity)
	for _, id := range []string{"1", "2"} {
		form := url.Values{"name": {"发布助手"}, "permission": {"write"}}
		reply := send(t, h, formRequest("/admin/agents", form, cookie), http.StatusCreated)
		body := reply.Body.String()
		if reply.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(body, "令牌 #"+id+" · 发布助手") || !strings.Contains(body, "权限为编辑和发布") ||
			!strings.Contains(body, `data-token-id="`+id+`"`) || !strings.Contains(body, `data-revoke-id="`+id+`"`) ||
			strings.Count(body, `value="ab_`) != 1 {
			t.Fatal("expected a single fresh token and the matching agent ID and permission")
		}
	}
	form := url.Values{"name": {"写作助手"}, "permission": {"draft"}}
	body := send(t, h, formRequest("/admin/agents", form, cookie), http.StatusCreated).Body.String()
	for _, text := range []string{`<option value="draft">仅草稿</option>`, "权限为仅草稿", `data-label="权限">仅草稿</td>`} {
		if !strings.Contains(body, text) {
			t.Fatalf("draft permission missing from agent page: %q", text)
		}
	}
	form.Set("permission", "unknown")
	send(t, h, formRequest("/admin/agents", form, cookie), http.StatusUnprocessableEntity)
	r := httptest.NewRequest("GET", "/admin/agents", nil)
	r.AddCookie(cookie)
	if strings.Contains(send(t, h, r, http.StatusOK).Body.String(), `id="agent-token"`) {
		t.Fatal("a list reload should never show the issuance receipt")
	}
}

func TestMCPDraftAgent(t *testing.T) {
	a, _ := testApp(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	agent, err := a.createAgent(ctx, "Writing assistant", "draft")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a.routes())
	t.Cleanup(server.Close)
	client := connectMCP(t, ctx, server.URL+"/mcp", agent.Token)
	tools, err := client.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 5 {
		t.Fatalf("draft tools: %+v, %v", tools, err)
	}
	for _, tool := range tools.Tools {
		switch tool.Name {
		case "list_posts", "get_post", "site_stats", "save_post", "import_markdown":
		default:
			t.Fatalf("unexpected tool for draft agent: %s", tool.Name)
		}
	}
	call := func(name string, args any, wantError bool) post {
		t.Helper()
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError != wantError {
			t.Fatalf("%s(%+v): %+v, %v", name, args, result, err)
		}
		if wantError {
			return post{}
		}
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var item post
		if err := json.Unmarshal(raw, &item); err != nil || item.ID == 0 {
			t.Fatalf("invalid %s result: %s, %v", name, raw, err)
		}
		return item
	}
	imported := call("import_markdown", mcpImport{Filename: "backup.md",
		Markdown: "---\ntitle: Backup\nstatus: published\npublish_at: 2026-01-01\n---\nBody"}, false)
	draft := call("save_post", postInput{Title: "First"}, false)
	edit := postInput{ID: draft.ID, Revision: draft.Revision, Title: "Edited", Markdown: "New body", Publication: "draft"}
	edited := call("save_post", edit, false)
	if imported.Status != "draft" || draft.Status != "draft" || edited.Status != "draft" ||
		edited.Slug != draft.Slug || edited.Markdown != edit.Markdown || edited.Revision != draft.Revision+1 {
		t.Fatalf("draft import or save failed: %+v, %+v, %+v", imported, draft, edited)
	}
	call("save_post", edit, true) // Stale even when the content matches.
	result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "set_publication", Arguments: mcpPublication{
		ID: edited.ID, Revision: edited.Revision, Action: "publish",
	}})
	if err == nil && !result.IsError {
		t.Fatal("draft agent accessed set_publication")
	}
	future := a.now().Add(time.Hour).Format(time.RFC3339)
	call("save_post", postInput{Title: "New", Publication: "publish"}, true)
	call("save_post", postInput{Title: "New", Publication: "schedule", Schedule: future}, true)
	edit.Revision, edit.Publication = edited.Revision, "keep"
	if saved := call("save_post", edit, false); saved.Revision != edited.Revision {
		t.Fatal("unchanged draft received a new revision")
	}
	edit.Schedule = future
	call("save_post", edit, true)
	for _, action := range []string{"publish", "schedule"} {
		edit.Publication, edit.Schedule = action, ""
		if action == "schedule" {
			edit.Schedule = future
		}
		call("save_post", edit, true)
		item, err := a.savePost(ctx, postInput{Title: action, Publication: action, Schedule: edit.Schedule})
		if err != nil {
			t.Fatal(err)
		}
		input := postInput{ID: item.ID, Revision: item.Revision, Title: item.Title, Slug: item.Slug}
		call("save_post", input, true) // Even an unchanged post must pass the status check.
		input.Markdown, input.Publication = "Changed", "keep"
		call("save_post", input, true)
		input.Publication = "draft"
		call("save_post", input, true)
		got := call("get_post", mcpPostID{ID: item.ID}, false)
		if got.Revision != item.Revision || got.Status != item.Status || got.Markdown != item.Markdown {
			t.Fatalf("protected post changed: %+v", got)
		}
	}
}

func TestAgentListDistinguishesDuplicateNames(t *testing.T) {
	a, clock := testApp(t)
	h := a.routes()
	cookie := loginTestAdmin(t, h)
	first, err := a.createAgent(t.Context(), "写作助手", "read")
	if err != nil {
		t.Fatal(err)
	}
	clock.Add(60)
	second, err := a.createAgent(t.Context(), "写作助手", "read")
	if err != nil {
		t.Fatal(err)
	}
	list := func(path string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.AddCookie(cookie)
		page := send(t, h, r, http.StatusOK).Body.String()
		if strings.Contains(page, first.Token) || strings.Contains(page, second.Token) {
			t.Fatal("agent list exposed a previously issued token")
		}
		return page
	}
	page := list("/admin/agents?revoked=1")
	if strings.Contains(page, "令牌 #1 已撤销") {
		t.Fatal("a query parameter cannot confirm revocation of an active token")
	}
	for _, text := range []string{
		"#1 · 签发于 2026-12-14 16:00", "#2 · 签发于 2026-12-14 16:01",
		`data-message="「写作助手」的令牌 #1 `, `data-message="「写作助手」的令牌 #2 `,
	} {
		if !strings.Contains(page, text) {
			t.Fatalf("missing agent identifier or timestamp %q", text)
		}
	}
	clock.Add(60)
	redirect := send(t, h, formRequest("/admin/agents/1/revoke", nil, cookie), http.StatusSeeOther)
	page = list(redirect.Header().Get("Location"))
	if !strings.Contains(page, "「写作助手」的令牌 #1 已撤销") || !strings.Contains(page, "撤销于 2026-12-14 16:02") ||
		strings.Contains(page, "/admin/agents/1/revoke") || !strings.Contains(page, "/admin/agents/2/revoke") {
		t.Fatal("revoking the first token should leave its namesake active")
	}
	send(t, h, formRequest("/admin/agents/99/revoke", nil, cookie), http.StatusNotFound)
	login := send(t, h, formRequest("/admin/agents/2/revoke", nil, nil), http.StatusSeeOther)
	if login.Header().Get("Location") != "/admin/login?next="+url.QueryEscape("/admin/agents") ||
		!strings.Contains(list("/admin/agents"), "/admin/agents/2/revoke") {
		t.Fatal("unsigned revocation should only redirect back to the list for a fresh decision")
	}
}
