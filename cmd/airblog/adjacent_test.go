package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAdjacentPostsFollowPublicFeed(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	h := a.routes()
	save := func(title, action string) post {
		t.Helper()
		input := postInput{Title: title, Markdown: "Body", Publication: action}
		if action == "schedule" {
			input.Schedule = a.now().Add(time.Minute).Format(time.RFC3339)
		}
		item, err := a.savePost(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	page := func(item post) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/posts/"+item.Slug, nil)
		return send(t, h, r, http.StatusOK).Body.String()
	}
	first := save("First", "publish")
	if strings.Contains(page(first), `aria-label="相邻文章"`) {
		t.Fatal("a single post should not show empty navigation")
	}

	clock.Add(60)
	middle := save("Middle", "publish")
	removed := save("Removed", "publish")
	last := save("New & Next", "publish")
	save("Draft", "draft")
	future := save("Future", "schedule")
	if _, err := a.db.ExecContext(ctx, "UPDATE posts SET trashed_at = ? WHERE id = ?", clock.Load(), removed.ID); err != nil {
		t.Fatal(err)
	}
	matches := func(got, want *post) bool {
		if got == nil || want == nil {
			return got == want
		}
		return got.Title == want.Title && got.Slug == want.Slug && got.Markdown == ""
	}
	check := func(item post, wantNewer, wantOlder *post) {
		t.Helper()
		newer, older, err := a.adjacentPosts(ctx, item)
		if err != nil || !matches(newer, wantNewer) || !matches(older, wantOlder) {
			t.Fatalf("neighbors of %s: newer=%+v older=%+v err=%v", item.Slug, newer, older, err)
		}
	}
	// Middle, Removed and New & Next have the same publication time.
	check(first, &middle, nil)
	check(middle, &last, &first)
	check(last, nil, &middle)
	body := page(middle)
	if !strings.Contains(body, `rel="prev" href="/posts/new-next"`) ||
		!strings.Contains(body, "New &amp; Next") || !strings.Contains(body, `rel="next" href="/posts/first"`) {
		t.Fatal("article should show both neighbors with escaped titles")
	}
	clock.Add(60)
	check(last, &future, &middle)
}
