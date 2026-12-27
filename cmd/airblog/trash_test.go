package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestTrashLifecycleAfterV2Upgrade(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	h := a.routes()
	admin := loginTestAdmin(t, h)
	file := beginUpload(t, h, admin, "notes.txt", 4, http.StatusCreated)
	if err := a.storeChunk(ctx, file, 0, []byte("data")); err != nil {
		t.Fatal(err)
	}
	input := postInput{Title: "Notes", Slug: "old-notes", Markdown: "Original", Publication: "publish"}
	item, err := a.savePostWithFiles(ctx, input, []string{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the v2 schema without disturbing the post or its linked file.
	if _, err := a.db.ExecContext(ctx, `DROP INDEX posts_trashed_at; ALTER TABLE posts DROP COLUMN trashed_at;
		DROP TABLE post_sequence; PRAGMA user_version = 2;`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, a.db); err != nil {
		t.Fatal(err)
	}
	saved, err := a.publicPost(ctx, item.Slug)
	if err != nil || saved.ID != item.ID || saved.Revision != item.Revision || saved.Markdown != item.Markdown {
		t.Fatalf("upgrade changed the article: %+v, %v", saved, err)
	}
	files, err := a.postAttachments(ctx, saved)
	if err != nil || len(files) != 1 || files[0].ID != file || files[0].Name != "notes.txt" {
		t.Fatalf("upgrade changed the attachments: %+v, %v", files, err)
	}

	postPath := "/admin/posts/" + strconv.FormatInt(item.ID, 10)
	change := func(action string, revision int64, confirm string, code int) {
		t.Helper()
		form := url.Values{"revision": {strconv.FormatInt(revision, 10)}, "confirm_slug": {confirm}}
		send(t, h, formRequest(postPath+"/"+action, form, admin), code)
	}
	get := func(path string, cookie *http.Cookie, code int) string {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		return send(t, h, r, code).Body.String()
	}
	public, private := "/downloads/"+file, "/admin/attachments/"+file
	get(public, nil, 200)
	change("trash", item.Revision, "", 303)
	get("/posts/"+item.Slug, nil, 404)
	get(postPath, admin, 404)
	get(public, nil, 404)
	get(private, admin, 404)
	if active, _, err := a.listPosts(ctx, 1, postFilter{}); err != nil || len(active) != 0 {
		t.Fatalf("trash appeared in the regular article list: %+v, %v", active, err)
	}
	trash, _, err := a.listPosts(ctx, 1, postFilter{Status: "trash"})
	if err != nil || len(trash) != 1 || trash[0].ID != item.ID || trash[0].Revision != item.Revision+1 {
		t.Fatalf("unexpected trash listing: %+v, %v", trash, err)
	}
	change("restore", item.Revision, "", 409)
	change("purge", item.Revision, item.Slug, 409)
	change("purge", trash[0].Revision, "incorrect", 422)
	confirmation := url.Values{"revision": {strconv.FormatInt(trash[0].Revision, 10)}, "confirm_slug": {item.Slug}}
	for _, extra := range []string{"&invalid=%", "&confirm_slug=other", "&revision=0"} {
		r := httptest.NewRequest(http.MethodPost, postPath+"/purge", strings.NewReader(confirmation.Encode()+extra))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(admin)
		send(t, h, r, http.StatusBadRequest)
	}
	if _, err := a.savePost(ctx, input); !errors.Is(err, errSlugTaken) {
		t.Fatalf("lost the reserved URL before purge: %v", err)
	}
	create := url.Values{"id": {"0"}, "revision": {"0"}, "title": {"New"}, "slug": {item.Slug}, "publication": {"keep"}}
	r := formRequest("/admin/posts/save", create, admin)
	r.Header.Set("Accept", "application/json")
	var problem struct{ TrashURL string }
	reply := send(t, h, r, http.StatusConflict)
	if err := json.Unmarshal(reply.Body.Bytes(), &problem); err != nil || problem.TrashURL != "/admin/?q=%2Fposts%2Fold-notes&status=trash" {
		t.Fatalf("missing link to the reserved slug: %+v, %v", problem, err)
	}
	get(problem.TrashURL, admin, http.StatusOK)
	saveFromOldTab := func() saveProblem {
		t.Helper()
		form := url.Values{"id": {strconv.FormatInt(item.ID, 10)}, "revision": {strconv.FormatInt(item.Revision, 10)},
			"title": {"Edited in another tab"}, "slug": {item.Slug}, "markdown": {"Unsaved"}, "publication": {"keep"}}
		r := formRequest("/admin/posts/save", form, admin)
		r.Header.Set("Accept", "application/json")
		var issue saveProblem
		if err := json.Unmarshal(send(t, h, r, http.StatusConflict).Body.Bytes(), &issue); err != nil {
			t.Fatal(err)
		}
		return issue
	}
	if issue := saveFromOldTab(); issue.Conflict || issue.TrashURL != problem.TrashURL {
		t.Fatalf("expected a recovery link instead of a missing editor: %+v", issue)
	}

	// Trashed attachments are still associated, even after unclaimed uploads expire.
	clock.Add(int64(uploadLifetime / time.Second))
	if err := a.cleanAttachments(ctx); err != nil {
		t.Fatal(err)
	}
	admin = loginTestAdmin(t, h)
	change("restore", trash[0].Revision, "", 303)
	restored, err := a.getPost(ctx, item.ID)
	if err != nil || restored.Status != "draft" || restored.PublishAt != nil || restored.Revision != trash[0].Revision+1 ||
		restored.Slug != item.Slug || restored.Markdown != item.Markdown {
		t.Fatalf("unexpected restored draft: %+v, %v", restored, err)
	}
	get("/posts/"+item.Slug, nil, 404)
	get(public, nil, 404)
	if get(private, admin, 200) != "data" {
		t.Fatal("restored file changed")
	}
	change("trash", item.Revision, "", 409)
	change("trash", restored.Revision, "", 303)
	change("purge", restored.Revision+1, item.Slug, 303)
	get(private, admin, 404)
	if err := a.cleanAttachments(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.attachmentDir, file)); !os.IsNotExist(err) {
		t.Fatal("purged file was not collected")
	}
	replacement, err := a.savePost(ctx, input)
	if err != nil || replacement.ID <= item.ID || replacement.Slug != item.Slug {
		t.Fatalf("expected the old URL with a fresh ID: %+v, %v", replacement, err)
	}
	if issue := saveFromOldTab(); issue.Conflict || issue.TrashURL != "" || !strings.Contains(issue.Message, "不存在") {
		t.Fatalf("a reused slug must not redirect the old editor to a different post: %+v", issue)
	}
	get(public, nil, 404)
}

func TestTrashNoticesDoNotReplay(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	admin := loginTestAdmin(t, h)
	post, err := a.savePost(t.Context(), postInput{Title: "Notes"})
	if err != nil {
		t.Fatal(err)
	}
	read := func(target string, receipt *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.AddCookie(admin)
		if receipt != nil {
			r.AddCookie(receipt)
		}
		return send(t, h, r, http.StatusOK)
	}
	for _, tc := range []struct{ action, notice string }{
		{"trash", "文章已移入回收站"}, {"restore", "文章已恢复为草稿"},
		{"trash", "文章已移入回收站"}, {"purge", "文章已永久删除"},
	} {
		form := url.Values{"revision": {strconv.FormatInt(post.Revision, 10)}, "confirm_slug": {post.Slug}}
		path := "/admin/posts/" + strconv.FormatInt(post.ID, 10) + "/" + tc.action + "?q=notes"
		response := send(t, h, formRequest(path, form, admin), http.StatusSeeOther)
		target := response.Header().Get("Location")
		cookies := response.Result().Cookies()
		if !strings.Contains(target, "q=notes") || len(cookies) != 1 {
			t.Fatalf("missing receipt or filter after %s", tc.action)
		}
		page := read(target, cookies[0])
		cleared := page.Result().Cookies()
		if !strings.Contains(page.Body.String(), tc.notice) || len(cleared) != 1 ||
			cleared[0].Name != cookies[0].Name || cleared[0].Path != cookies[0].Path || cleared[0].MaxAge >= 0 {
			t.Fatalf("expected a single-use notice after %s", tc.action)
		}
		if strings.Contains(read(target, nil).Body.String(), tc.notice) {
			t.Fatalf("replayed %s on reload", tc.action)
		}
		post.Revision++
	}
	if strings.Contains(read("/admin/?done=purge", nil).Body.String(), "文章已永久删除") {
		t.Fatal("a stale URL cannot confirm deletion")
	}
}

func TestMCPRejectsTrashedPost(t *testing.T) {
	a, _ := testApp(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	item, err := a.savePost(ctx, postInput{Title: "Private", Markdown: "Secret"})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := a.createAgent(ctx, "Editor", "write")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a.routes())
	t.Cleanup(server.Close)
	client := connectMCP(t, ctx, server.URL+"/mcp", agent.Token)
	if err := a.changeTrash(ctx, item.ID, item.Revision, "trash", ""); err != nil {
		t.Fatal(err)
	}
	// Even knowing the new revision must not allow an agent to bypass the trash.
	for _, call := range []mcp.CallToolParams{
		{Name: "get_post", Arguments: mcpPostID{ID: item.ID}},
		{Name: "list_posts", Arguments: mcpPage{Status: "trash"}},
		{Name: "set_publication", Arguments: mcpPublication{ID: item.ID, Revision: item.Revision + 1, Action: "publish"}},
		{Name: "save_post", Arguments: postInput{ID: item.ID, Revision: item.Revision + 1, Title: "New", Slug: item.Slug, Publication: "publish"}},
	} {
		result, err := client.CallTool(ctx, &call)
		if err != nil || !result.IsError {
			t.Fatalf("expected %s to reject a trashed post: %+v, %v", call.Name, result, err)
		}
	}
}
