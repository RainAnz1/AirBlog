package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestPostExportRoundTrip(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	const path = "/admin/posts/export.zip"
	send(t, h, httptest.NewRequest("GET", path, nil), http.StatusSeeOther)
	admin := loginTestAdmin(t, h)
	ctx := t.Context()
	const title = "示例: \"引号\" # 标题"
	var posts []post
	for _, input := range []postInput{
		{Title: title, Slug: strings.Repeat("文", 100), Markdown: "\n# " + title + "\n\nBody\n"},
		{Title: "Live", Markdown: strings.Repeat("x", maxMarkdown), Publication: "publish"},
		{Title: "Next", Publication: "schedule", Schedule: a.now().Add(time.Hour).Format(time.RFC3339)},
		{Title: "Old title", Slug: "legacy", Markdown: "Original\r\nMarkdown\r\n"},
	} {
		item, err := a.savePost(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		posts = append(posts, item)
	}
	// A pre-v3 site could have multi-line titles. The archive must retain the
	// source title and importing it must yield an editable single-line title.
	if _, err := a.db.ExecContext(ctx, "UPDATE posts SET title = ? WHERE slug = 'legacy'", "Old\ntitle"); err != nil {
		t.Fatal(err)
	}
	trash, err := a.savePost(ctx, postInput{Title: "Discarded"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.ExecContext(ctx, "UPDATE posts SET trashed_at = ? WHERE id = ?", a.now().Unix(), trash.ID); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", path, nil)
	r.AddCookie(admin)
	w := send(t, h, r, http.StatusOK)
	if w.Header().Get("Content-Type") != "application/zip" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") ||
		!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("unexpected download headers: %v", w.Header())
	}
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil || len(archive.File) != len(posts) {
		t.Fatalf("expected one Markdown file per active post: %v", err)
	}
	restored, _ := testApp(t)
	for i, entry := range archive.File {
		want := posts[i]
		if !fs.ValidPath(entry.Name) || !strings.HasPrefix(entry.Name, fmt.Sprintf("posts/%04d-", want.ID)) ||
			len(entry.Name) > 255 || strings.Count(entry.Name, "/") != 1 {
			t.Fatalf("unsafe export name: %q", entry.Name)
		}
		f, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		header, _, err := markdownHeader(string(data))
		if err != nil {
			t.Fatal(err)
		}
		var info struct {
			Title     string
			Status    string
			PublishAt *time.Time `yaml:"publish_at"`
		}
		if err := yaml.Unmarshal([]byte(header), &info); err != nil || info.Status != want.Status ||
			(info.PublishAt == nil) != (want.PublishAt == nil) || (info.PublishAt != nil && !info.PublishAt.Equal(*want.PublishAt)) {
			t.Fatalf("incorrect publication metadata in %s: %v", entry.Name, err)
		}
		if want.Slug == "legacy" && info.Title != "Old\ntitle" {
			t.Fatal("export changed the original title")
		}
		input, err := parseMarkdown(entry.Name, string(data))
		if err != nil {
			t.Fatal(err)
		}
		item, err := restored.savePost(ctx, input)
		if err != nil || item.Status != "draft" || item.Title != want.Title || item.Slug != want.Slug || item.Markdown != want.Markdown {
			t.Fatalf("failed to restore %s as a draft: %v", entry.Name, err)
		}
	}
}

func TestPostExportUsesStatusWhenEachPostIsRead(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	schedule := a.now().Add(2 * time.Second).Format(time.RFC3339)
	var upperID int64
	for _, title := range []string{"First", "Second"} {
		item, err := a.savePost(ctx, postInput{Title: title, Publication: "schedule", Schedule: schedule})
		if err != nil {
			t.Fatal(err)
		}
		upperID = item.ID
	}
	if _, err := a.savePost(ctx, postInput{Title: "After the cutoff"}); err != nil {
		t.Fatal(err)
	}
	// The first row is read a second before publication, the second exactly at it.
	a.now = func() time.Time { return time.Unix(clock.Add(1), 0).UTC() }
	var out bytes.Buffer
	if err := a.writePostsZIP(ctx, &out, upperID); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil || len(archive.File) != 2 {
		t.Fatalf("expected exactly the two posts within the ID cutoff: %v", err)
	}
	for i, want := range []string{"scheduled", "published"} {
		name := archive.File[i].Name
		data, err := fs.ReadFile(archive, name)
		if err != nil || !strings.Contains(string(data), "\nstatus: "+want+"\n") {
			t.Fatalf("%s: expected %s, got %q, %v", name, want, data, err)
		}
	}
}

func TestCancelledPostExportIsNotACompleteZIP(t *testing.T) {
	a, _ := testApp(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	if err := a.writePostsZIP(ctx, &out, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if _, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len())); err == nil {
		t.Fatal("cancelled export looks like a successful empty ZIP")
	}
}
