package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"
)

func TestKeepPreservesRevisionUntilAnAttachmentChanges(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	input := postInput{Title: "Notes", Slug: "notes", Markdown: "Body", Publication: "keep"}
	item, err := a.savePost(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	input.ID, input.Revision = item.ID, item.Revision
	clock.Add(60)
	saved, err := a.savePost(ctx, input)
	if err != nil || saved.Revision != item.Revision || !saved.UpdatedAt.Equal(item.UpdatedAt) || saved.Markdown != input.Markdown {
		t.Fatalf("unchanged save: %+v, %v", saved, err)
	}

	h := a.routes()
	id := beginUpload(t, h, loginTestAdmin(t, h), "note.txt", 1, http.StatusCreated)
	if err := a.storeChunk(ctx, id, 0, []byte("x")); err != nil {
		t.Fatal(err)
	}
	added, err := a.savePostWithFiles(ctx, input, []string{id}, nil)
	if err != nil || added.Revision != item.Revision+1 || !added.UpdatedAt.Equal(a.now()) {
		t.Fatalf("attachment-only addition: %+v, %v", added, err)
	}
	// Another tab still has the same text, but an older attachment list.
	if _, err := a.savePost(ctx, input); !errors.Is(err, errPostChanged) {
		t.Fatalf("expected a stale revision conflict, got %v", err)
	}
	input.Revision = added.Revision
	removed, err := a.savePostWithFiles(ctx, input, nil, []string{id})
	if err != nil || removed.Revision != added.Revision+1 {
		t.Fatalf("attachment-only removal: %+v, %v", removed, err)
	}
}

func TestEditorRoundTripOfAgentPost(t *testing.T) {
	a, _ := testApp(t)
	ctx := t.Context()
	created, err := a.savePost(ctx, postInput{Title: "Article", Slug: "custom", Markdown: "A\r\nB"})
	if err != nil {
		t.Fatal(err)
	}
	edit := postInput{ID: created.ID, Revision: created.Revision, Title: created.Title,
		Slug: created.Slug, Markdown: "A\nB", fromEditor: true}
	unchanged, err := a.savePost(ctx, edit)
	if err != nil || unchanged.Revision != created.Revision || unchanged.Markdown != created.Markdown {
		t.Fatalf("unchanged textarea rewrote the original: %+v, %v", unchanged, err)
	}
	edit.Slug = ""
	renamed, err := a.savePost(ctx, edit)
	if err != nil || renamed.Slug != "article" || renamed.Revision != created.Revision+1 {
		t.Fatalf("clearing the slug in the editor should regenerate it: %+v, %v", renamed, err)
	}
}

func TestPublicationOnlyPreservesOlderContent(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	const title, body = "Old\ntitle", "Original\r\nMarkdown"
	now := a.now()
	_, err := a.db.ExecContext(ctx, `INSERT INTO posts (id, title, slug, markdown, publish_at, updated_at)
		VALUES (1, ?, 'custom', ?, ?, ?)`, title, body, now.Unix(), now.Unix())
	if err != nil {
		t.Fatal(err)
	}
	clock.Add(60)
	item, err := a.setPublication(ctx, mcpPublication{ID: 1, Revision: 1, Action: "publish"})
	if err != nil || item.PublishAt == nil || !item.PublishAt.Equal(now) {
		t.Fatalf("republishing changed the original publication date: %+v, %v", item, err)
	}
	item, err = a.setPublication(ctx, mcpPublication{ID: 1, Revision: 2, Action: "draft"})
	if err != nil || item.Status != "draft" || item.PublishAt != nil || item.Revision != 3 ||
		item.Title != title || item.Slug != "custom" || item.Markdown != body {
		t.Fatalf("unpublishing should preserve all content: %+v, %v", item, err)
	}
}

func TestWebSaveRequiresExplicitPublicationAction(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	admin := loginTestAdmin(t, h)
	item, err := a.savePost(t.Context(), postInput{Title: "Live", Markdown: "Public", Publication: "publish"})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"id": {strconv.FormatInt(item.ID, 10)}, "revision": {strconv.FormatInt(item.Revision, 10)},
		"title": {item.Title}, "slug": {item.Slug}, "markdown": {"Unfinished edits"},
	}
	for _, actions := range [][]string{nil, {""}, {"keep", "draft"}, {"unexpected"}} {
		form["publication"] = actions
		r := formRequest("/admin/posts/save", form, admin)
		r.Header.Set("Accept", "application/json")
		send(t, h, r, http.StatusUnprocessableEntity)
	}
	current, err := a.publicPost(t.Context(), item.Slug)
	if err != nil || current.Markdown != item.Markdown || current.Revision != item.Revision {
		t.Fatalf("ambiguous save changed the public post: %+v, %v", current, err)
	}
	form.Set("publication", "draft")
	send(t, h, formRequest("/admin/posts/save", form, admin), http.StatusSeeOther)
	current, err = a.getPost(t.Context(), item.ID)
	if err != nil || current.Status != "draft" || current.Markdown != form.Get("markdown") {
		t.Fatalf("explicit draft action was not honored: %+v, %v", current, err)
	}
}

func TestScheduledEditorAtPublicationTime(t *testing.T) {
	for _, action := range []string{"keep", "schedule"} {
		t.Run(action, func(t *testing.T) {
			a, clock := testApp(t)
			ctx := t.Context()
			h := a.routes()
			cookie := loginTestAdmin(t, h)
			at := a.now().Add(time.Minute)
			item, err := a.savePost(ctx, postInput{Title: "News", Markdown: "Original",
				Publication: "schedule", Schedule: at.Format(time.RFC3339)})
			if err != nil {
				t.Fatal(err)
			}
			form := url.Values{
				"id": {strconv.FormatInt(item.ID, 10)}, "revision": {strconv.FormatInt(item.Revision, 10)},
				"title": {item.Title}, "slug": {item.Slug}, "markdown": {"Updated"},
				"publication": {action}, "check_scheduled": {"1"},
			}
			wantStatus, wantTime := "published", at
			if action == "schedule" {
				wantStatus, wantTime = "scheduled", at.Add(time.Hour)
				form.Set("schedule", wantTime.In(a.zone).Format("2006-01-02T15:04"))
			}
			save := func(code int) []byte {
				t.Helper()
				r := formRequest("/admin/posts/save", form, cookie)
				r.Header.Set("Accept", "application/json")
				return send(t, h, r, code).Body.Bytes()
			}
			clock.Store(at.Unix())
			var problem struct{ WentLive, Conflict bool }
			if err := json.Unmarshal(save(http.StatusUnprocessableEntity), &problem); err != nil || !problem.WentLive || problem.Conflict {
				t.Fatalf("missing publication warning: %+v, %v", problem, err)
			}
			current, err := a.publicPost(ctx, item.Slug)
			if err != nil || current.Revision != item.Revision || current.Markdown != item.Markdown {
				t.Fatalf("unconfirmed edit changed the public article: %+v, %v", current, err)
			}
			form.Del("check_scheduled")
			save(http.StatusOK)
			current, err = a.getPost(ctx, item.ID)
			if err != nil || current.Revision != item.Revision+1 || current.Markdown != "Updated" ||
				current.Status != wantStatus || current.PublishAt == nil || !current.PublishAt.Equal(wantTime) {
				t.Fatalf("confirmed edit: %+v, %v", current, err)
			}
		})
	}
}
