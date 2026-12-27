package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func beginInlineImage(t *testing.T, h http.Handler, admin *http.Cookie, size, want int) string {
	t.Helper()
	form := url.Values{"name": {"photo.png"}, "size": {strconv.Itoa(size)}, "inline": {"1"}}
	w := send(t, h, formRequest("/admin/attachments", form, admin), want)
	if want != http.StatusCreated {
		return ""
	}
	var upload struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &upload); err != nil || !attachmentID.MatchString(upload.ID) {
		t.Fatalf("invalid image upload: %s", w.Body.String())
	}
	return upload.ID
}

func putImageChunk(t *testing.T, h http.Handler, admin *http.Cookie, id string, offset int, data string, want int) {
	t.Helper()
	r := httptest.NewRequest("POST", "/admin/attachments/"+id+"?offset="+strconv.Itoa(offset), strings.NewReader(data))
	r.Header.Set("Content-Type", "image/png")
	r.AddCookie(admin)
	send(t, h, r, want)
}

func TestInlineImageHeadersAndRetries(t *testing.T) {
	a, _ := testApp(t)
	h := a.routes()
	admin := loginTestAdmin(t, h)
	beginInlineImage(t, h, admin, maxImageSize+1, http.StatusRequestEntityTooLarge)
	beginInlineImage(t, h, admin, maxImageSize, http.StatusCreated)
	for _, tc := range []struct{ data, kind string }{
		{"\xff\xd8\xff\xe0", "image/jpeg"},
		{"\x89PNG\r\n\x1a\n", "image/png"},
		{"GIF89a", "image/gif"},
		{"RIFF\x10\x00\x00\x00WEBPVP8 ", "image/webp"},
	} {
		// The signature spans chunks. Neither the extension nor request header
		// should determine the type returned by the preview.
		id := beginInlineImage(t, h, admin, len(tc.data), http.StatusCreated)
		putImageChunk(t, h, admin, id, 0, tc.data[:2], http.StatusNoContent)
		preview := func(status int) *httptest.ResponseRecorder {
			t.Helper()
			r := httptest.NewRequest("GET", "/admin/images/"+id, nil)
			r.AddCookie(admin)
			return send(t, h, r, status)
		}
		preview(http.StatusNotFound)
		putImageChunk(t, h, admin, id, 2, tc.data[2:], http.StatusNoContent)
		putImageChunk(t, h, admin, id, 2, tc.data[2:], http.StatusNoContent)
		w := preview(http.StatusOK)
		if w.Header().Get("Content-Type") != tc.kind || w.Body.String() != tc.data {
			t.Fatalf("incorrect %s preview: %v", tc.kind, w.Header())
		}
		// A matching final chunk does not prove the earlier bytes are intact.
		if err := os.WriteFile(filepath.Join(a.attachmentDir, id), []byte("xx"+tc.data[2:]), 0600); err != nil {
			t.Fatal(err)
		}
		putImageChunk(t, h, admin, id, 2, tc.data[2:], http.StatusUnsupportedMediaType)
		preview(http.StatusNotFound)
	}
	for _, data := range []string{"<svg></svg>", "<html>not a PNG</html>", "BMbitmap"} {
		id := beginInlineImage(t, h, admin, len(data), http.StatusCreated)
		putImageChunk(t, h, admin, id, 0, data[:2], http.StatusNoContent)
		for range 2 {
			putImageChunk(t, h, admin, id, 2, data[2:], http.StatusUnsupportedMediaType)
		}
		if _, err := a.savePostWithFiles(t.Context(), postInput{Title: "Rejected"}, []string{id}, nil); err == nil {
			t.Fatal("rejected image was marked complete")
		}
	}
}

func TestInlineImagePublication(t *testing.T) {
	a, clock := testApp(t)
	ctx := t.Context()
	h := a.routes()
	admin := loginTestAdmin(t, h)
	get := func(path string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		return send(t, h, r, want)
	}
	const gif = "GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02\x44\x01\x00;"
	id := beginInlineImage(t, h, admin, len(gif), http.StatusCreated)
	file := beginUpload(t, h, admin, "regular.gif", int64(len(gif)), http.StatusCreated)
	for _, key := range []string{id, file} {
		putImageChunk(t, h, admin, key, 0, gif, http.StatusNoContent)
	}
	public, preview := "/images/"+id, "/admin/images/"+id
	get(public, nil, 404)
	get(preview, nil, 303)
	get(preview, admin, 200)
	get("/admin/images/"+file, admin, 404)
	original := get("/admin/attachments/"+id, admin, 200)
	if !strings.HasPrefix(original.Header().Get("Content-Disposition"), "attachment;") || original.Body.String() != gif {
		t.Fatal("admin image download should return the original file as an attachment")
	}
	form := url.Values{"id": {"0"}, "revision": {"0"}, "title": {""}, "add_file": {id}, "publication": {"draft"}}
	editor := send(t, h, formRequest("/admin/posts/save", form, admin), http.StatusUnprocessableEntity)
	if !strings.Contains(editor.Body.String(), `data-id="`+id+`" data-inline`) {
		t.Fatal("validation error lost the pending image marker")
	}

	body := "![photo](" + public + ")\n\n[regular](/images/" + file + ")"
	input := postInput{Title: "Pictures", Markdown: body, Publication: "draft"}
	item, err := a.savePostWithFiles(ctx, input, []string{id, file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	files, err := a.postAttachments(ctx, item)
	if err != nil || len(files) != 2 || !files[0].Inline || files[1].Inline {
		t.Fatalf("missing image markers: %+v, %v", files, err)
	}
	get(public, nil, 404)
	get(preview, admin, 200)
	save := func(markdown, action string) {
		t.Helper()
		input.ID, input.Revision = item.ID, item.Revision
		input.Markdown, input.Publication = markdown, action
		input.Schedule = a.now().Add(time.Minute).Format(time.RFC3339)
		item, err = a.savePost(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
	}
	save(body, "schedule")
	get(public, nil, 404)
	clock.Add(60)
	w := get(public, nil, 200)
	if w.Body.String() != gif || w.Header().Get("Content-Type") != "image/gif" ||
		w.Header().Get("Content-Disposition") != "inline" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(w.Header().Get("Cache-Control"), "no-store") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("unexpected inline response: %v", w.Header())
	}
	get("/downloads/"+id, nil, 404)
	get("/downloads/"+file, nil, 200)
	get("/images/"+file, nil, 404)
	page := get("/posts/pictures", nil, 200).Body.String()
	if !strings.Contains(page, public) || strings.Contains(page, "/downloads/"+id) || !strings.Contains(page, "/downloads/"+file) {
		t.Fatal("inline images must not appear as downloadable attachments")
	}

	save("<!-- ![hidden]("+public+") -->\n\n~~~\n"+body+"\n~~~\n\n"+
		"![remote](https://example.org"+public+") [link]("+public+")", "keep")
	get(public, nil, 404)
	// A different article linking to the image cannot make it public.
	if _, err := a.savePost(ctx, postInput{Title: "Other", Markdown: body, Publication: "publish"}); err != nil {
		t.Fatal(err)
	}
	get(public, nil, 404)
	get(preview, admin, 200)
	save("![photo][id]\n\n[id]: "+public+"#view", "keep")
	get(public, nil, 200)
	if _, err := a.db.ExecContext(ctx, "UPDATE posts SET trashed_at = ? WHERE id = ?", clock.Load(), item.ID); err != nil {
		t.Fatal(err)
	}
	get(public, nil, 404)
	get(preview, admin, 404)
	get("/admin/attachments/"+id, admin, 404)
}

func TestEditorRequiresAvailableImagesBeforePublication(t *testing.T) {
	a, _ := testApp(t)
	ctx := t.Context()
	h := a.routes()
	admin := loginTestAdmin(t, h)
	image := beginInlineImage(t, h, admin, 6, http.StatusCreated)
	putImageChunk(t, h, admin, image, 0, "GIF89a", http.StatusNoContent)
	path := "/images/" + image
	original, err := a.savePost(ctx, postInput{Title: "Article", Markdown: "Live", Publication: "publish"})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"id": {"1"}, "revision": {"1"}, "title": {original.Title}, "slug": {original.Slug},
		"publication": {"keep"}, "markdown": {"![draft](" + path + ")"}}
	save := func(status int) string {
		t.Helper()
		return send(t, h, formRequest("/admin/posts/save", form, admin), status).Body.String()
	}
	// Pasting text into another tab must neither claim a pending file nor publish a broken reference.
	if page := save(422); !strings.Contains(page, path+" 不可用") {
		t.Fatal("missing guidance for a copied image URL")
	}
	if live, history, err := a.postHistory(ctx, original.ID); err != nil || live.Revision != 1 || len(history) != 0 {
		t.Fatalf("failed publication changed revision or history: %+v, %v", live, err)
	}
	send(t, h, httptest.NewRequest("GET", path, nil), 404)
	form.Set("publication", "draft")
	save(303)
	form.Set("publication", "publish")
	form.Set("revision", "2")
	save(422)
	form.Set("add_file", image)
	save(303)
	send(t, h, httptest.NewRequest("GET", path, nil), 200)
	// Removing the linked file must roll back until the reference is removed too.
	form.Set("revision", "3")
	form.Del("add_file")
	form.Set("remove_file", image)
	save(422)
	send(t, h, httptest.NewRequest("GET", path, nil), 200)
	form.Set("markdown", "No image")
	save(303)
	send(t, h, httptest.NewRequest("GET", path, nil), 404)
	form.Del("remove_file")
	form.Set("revision", "4")
	form.Set("source_revision", "3")
	form.Set("publication", "keep")
	form.Set("markdown", "![draft]("+path+")")
	if page := save(422); !strings.Contains(page, "已载入版本 3") || !strings.Contains(page, `name="source_revision" value="3"`) {
		t.Fatal("a failed plain HTML save lost the history warning")
	}
	// The stale editor must point out that file bytes are not part of a text merge.
	file := beginUpload(t, h, admin, "notes.txt", 1, http.StatusCreated)
	if err := a.storeChunk(ctx, file, 0, []byte("x")); err != nil {
		t.Fatal(err)
	}
	form.Set("revision", "3")
	form.Set("add_file", file)
	if page := save(409); !strings.Contains(page, "下载原件") || !strings.Contains(page, "/admin/attachments/"+file) {
		t.Fatal("conflict did not preserve the pending file for download")
	}
}
