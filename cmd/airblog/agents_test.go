package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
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
	r := httptest.NewRequest("GET", "/admin/agents", nil)
	r.AddCookie(cookie)
	if strings.Contains(send(t, h, r, http.StatusOK).Body.String(), `id="agent-token"`) {
		t.Fatal("a list reload should never show the issuance receipt")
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
