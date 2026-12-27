package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed templates/*.html style.css assets/*.css assets/*.js assets/*.svg assets/*.webp
var webFiles embed.FS

// Only URLs with the current file's content hash can be cached across releases.
var assetURLs = func() map[string]string {
	names, err := fs.Glob(webFiles, "assets/*")
	if err != nil {
		panic(err)
	}
	urls := make(map[string]string, len(names)+1)
	for _, name := range append(names, "style.css") {
		data, err := webFiles.ReadFile(name)
		if err != nil {
			panic(err)
		}
		hash := sha256.Sum256(data)
		urls["/"+name] = "/" + name + "?v=" + hex.EncodeToString(hash[:10])
	}
	return urls
}()

func assetURL(path string) string {
	if versioned, ok := assetURLs[path]; ok {
		return versioned
	}
	return path
}

type view struct {
	Title, Section, Error, Notice string
	Post                          post
	Posts                         []post
	Featured                      *post
	Newer, Older                  *post
	Canonical                     string
	Archive                       bool
	Query, Status                 string
	ListQuery                     string
	Page                          int
	Year                          int
	Article                       *renderedArticle
	Form                          postInput
	SourceRevision                int64
	Attachments                   []attachment
	Schedule, Zone                string
	Prev, Next                    string
	Stats                         siteStats
	Visits                        []visit
	FilterIP, FilterPath          string
	Agents                        []agent
	Receipt                       *agentReceipt
	LoginNext                     string
	SiteKey, Action               string
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	assets, err := fs.Sub(webFiles, "assets")
	if err != nil {
		panic(err)
	}
	mux.HandleFunc("GET /{$}", a.requireVisit(a.home))
	mux.HandleFunc("GET /posts/{slug}", a.requireVisit(a.readPost))
	mux.HandleFunc("GET /p/{id}", a.requireVisit(a.followPermalink))
	mux.HandleFunc("GET /feed.xml", a.feed)
	mux.HandleFunc("GET /sitemap.xml", a.sitemap)
	mux.HandleFunc("GET /robots.txt", a.robots)
	mux.HandleFunc("GET /downloads/{id}", a.requireVisit(a.downloadAttachment))
	mux.HandleFunc("GET /images/{id}", a.requireVisit(a.publicImage))
	mux.HandleFunc("POST /turnstile/verify", a.verifyVisit)
	mux.HandleFunc("GET /turnstile/verify", a.verifyVisit)
	mux.Handle("GET /style.css", http.FileServerFS(webFiles))
	mux.Handle("GET /assets/{filename}", http.StripPrefix("/assets/", http.FileServerFS(assets)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.db.PingContext(r.Context()); err != nil {
			http.Error(w, "Unavailable", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /admin/login", func(w http.ResponseWriter, r *http.Request) {
		a.render(w, http.StatusOK, "login", view{Title: "登录", LoginNext: loginTarget(r.URL.Query().Get("next"))})
	})
	mux.HandleFunc("POST /admin/login", a.login)
	mux.HandleFunc("POST /admin/logout", a.requireAdmin(a.logout))
	mux.HandleFunc("GET /admin/{$}", a.requireAdmin(a.adminPosts))
	mux.HandleFunc("GET /admin/posts/new", a.requireAdmin(a.editPost))
	mux.HandleFunc("GET /admin/posts/export.zip", a.requireAdmin(a.exportPosts))
	mux.HandleFunc("GET /admin/posts/{id}", a.requireAdmin(a.editPost))
	mux.HandleFunc("GET /admin/posts/{id}/history", a.requireAdmin(a.historyPage))
	mux.HandleFunc("GET /admin/posts/{id}/history/{revision}", a.requireAdmin(a.editPost))
	mux.HandleFunc("POST /admin/posts/{id}/{action}", a.requireAdmin(a.manageTrash))
	mux.HandleFunc("POST /admin/posts/save", a.requireAdmin(a.submitPost))
	mux.HandleFunc("POST /admin/posts/import", a.requireAdmin(a.importPost))
	mux.HandleFunc("POST /admin/posts/preview", a.requireAdmin(a.previewPost))
	mux.HandleFunc("POST /admin/attachments", a.requireAdmin(a.startAttachment))
	mux.HandleFunc("POST /admin/attachments/{id}", a.requireAdmin(a.writeAttachment))
	mux.HandleFunc("DELETE /admin/attachments/{id}", a.requireAdmin(a.cancelAttachment))
	mux.HandleFunc("GET /admin/attachments/{id}", a.requireAdmin(a.adminDownload))
	mux.HandleFunc("GET /admin/images/{id}", a.requireAdmin(a.adminImage))
	mux.HandleFunc("GET /admin/traffic", a.requireAdmin(a.traffic))
	mux.HandleFunc("GET /admin/agents", a.requireAdmin(a.agentPage))
	mux.HandleFunc("POST /admin/agents", a.requireAdmin(a.issueAgent))
	mux.HandleFunc("POST /admin/agents/{id}/revoke", a.requireAdmin(a.revokeAgent))
	mux.Handle("/mcp", a.mcpHandler())

	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentPolicy(false))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/admin") || r.URL.Path == "/mcp" {
			h.Set("Cache-Control", "no-store")
			h.Set("X-Robots-Tag", "noindex")
		} else if versioned, ok := assetURLs[r.URL.Path]; ok && versioned == r.URL.RequestURI() {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		if r.Method == http.MethodPost {
			maxBody := int64(2 << 20)
			switch path := r.URL.Path; {
			case path == "/mcp":
				maxBody = 4 << 20
			case path == "/admin/posts/import":
				maxBody = maxMarkdownFile + (32 << 10)
			case strings.HasPrefix(path, "/admin/attachments/"):
				maxBody = chunkSize
			case path == "/admin/attachments", path == "/admin/login", path == "/admin/agents", path == "/turnstile/verify":
				maxBody = 8 << 10
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		protected.ServeHTTP(w, r)
	})
}

func contentPolicy(widget bool) string {
	sources := "script-src 'self';"
	if widget {
		sources = "script-src 'self' https://challenges.cloudflare.com; frame-src https://challenges.cloudflare.com;"
	}
	return "default-src 'none'; style-src 'self'; " + sources + " connect-src 'self'; img-src 'self' https:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
}

func (a *app) templates() *template.Template {
	return template.Must(template.New("").Funcs(template.FuncMap{
		"asset":           assetURL,
		"siteName":        func() string { return a.config.siteName },
		"siteDescription": func() string { return a.config.siteDescription },
		"discovery":       a.discoveryEnabled,
		"permalink":       func(id int64) string { return a.config.siteURL + "/p/" + strconv.FormatInt(id, 10) },
		"attachmentLimit": func() int64 { return maxAttachmentSize },
		"imageLimit":      func() int64 { return maxImageSize },
		"markdownLimit":   func() int { return maxMarkdown },
		"importLimit":     func() int { return maxMarkdownFile },
		"date":            func(t time.Time) string { return t.In(a.zone).Format("2006 年 01 月 02 日") },
		"stamp":           func(t time.Time) string { return t.In(a.zone).Format("2006-01-02 15:04") },
		"status": func(s string) string {
			return map[string]string{"draft": "草稿", "scheduled": "定时发布", "published": "已发布", "trash": "回收站"}[s]
		},
	}).ParseFS(webFiles, "templates/*.html"))
}

func (a *app) render(w http.ResponseWriter, code int, name string, data view) bool {
	data.Year = a.now().In(a.zone).Year()
	if name == "login" {
		data.Section = "login"
		if keys := a.turnstile.active; keys != nil {
			data.SiteKey, data.Action = keys.SiteKey, loginAction
		}
	}
	if data.SiteKey != "" {
		w.Header().Set("Content-Security-Policy", contentPolicy(true))
	}
	// Even a missing article can turn public at its scheduled time. Do not
	// reuse stale HTML or a cached 404 without checking with the app first.
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-cache")
	}
	var output bytes.Buffer
	if err := a.webTemplates.ExecuteTemplate(&output, name, data); err != nil {
		a.internalError(w, err)
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, err := w.Write(output.Bytes())
	return err == nil
}

func (a *app) internalError(w http.ResponseWriter, err error) {
	slog.Error("AirBlog request", "error", err)
	http.Error(w, "请求处理失败，请稍后重试。", http.StatusInternalServerError)
}

func pageNumber(value string) int {
	page, err := strconv.Atoi(value)
	if err != nil || page < 1 || page > 10000 {
		return 1
	}
	return page
}

// Rebuild listing links from known filters only. No caller-supplied return URL.
func (a *app) listingParams(r *http.Request, public bool) url.Values {
	params := r.URL.Query()
	values := url.Values{}
	if page := pageNumber(params.Get("page")); page > 1 {
		values.Set("page", strconv.Itoa(page))
	}
	q := strings.TrimSpace(params.Get("q"))
	if public {
		if params.Get("archive") == "1" {
			values.Set("archive", "1")
		}
	} else {
		switch status := params.Get("status"); status {
		case "published", "scheduled", "draft", "trash":
			values.Set("status", status)
		}
		if path, ok := a.blogPath(q, r.Host); ok && path != "/" {
			q = path
		}
	}
	if q != "" {
		values.Set("q", q)
	}
	return values
}

func querySuffix(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	return "?" + values.Encode()
}

func (a *app) postListing(w http.ResponseWriter, r *http.Request, code int, data view, public bool) {
	params := a.listingParams(r, public)
	page := pageNumber(params.Get("page"))
	data.Page, data.Query, data.Status = page, params.Get("q"), params.Get("status")
	data.Archive = params.Has("archive")
	if utf8.RuneCountInString(data.Query) > 150 {
		if public {
			http.Error(w, "搜索词不能超过 150 个字符。", http.StatusBadRequest)
			return
		}
		data.Error = "请将搜索词缩短至 150 个字符以内，或粘贴本站的有效文章链接。"
		a.render(w, http.StatusBadRequest, "adminPosts", data)
		return
	}
	if !public {
		data.ListQuery = querySuffix(params)
	}
	items, more, err := a.listPosts(r.Context(), page, postFilter{
		Public: public, Archive: data.Archive, Query: data.Query, Status: data.Status,
	})
	if err != nil {
		a.internalError(w, err)
		return
	}
	pageLink := func(number int) string {
		params.Set("page", strconv.Itoa(number))
		if public {
			return "/" + querySuffix(params)
		}
		return "/admin/" + querySuffix(params)
	}
	if page > 1 {
		data.Prev = pageLink(page - 1)
	}
	if more && page < 10000 {
		data.Next = pageLink(page + 1)
	}
	name := "adminPosts"
	if public {
		name = "home"
		if a.config.siteURL != "" && page == 1 && !data.Archive && data.Query == "" {
			data.Canonical = a.config.siteURL + "/"
		}
		switch {
		case data.Query != "":
			data.Title = "搜索结果"
		case data.Archive:
			data.Title = "文章归档"
		case page == 1 && len(items) > 0:
			data.Featured, items = &items[0], items[1:]
			data.Featured.summarize(false)
		}
		if !data.Archive {
			defaults := []string{"/assets/notebook.webp", "/assets/assistant.webp"}
			for i := range items {
				items[i].summarize(data.Query == "")
				if data.Featured != nil && items[i].Cover == "" && i < len(defaults) {
					items[i].Cover = defaults[i]
				}
			}
		}
	}
	data.Posts = items
	if a.render(w, code, name, data) && public {
		a.recordView(r, "/")
	}
}

func (a *app) home(w http.ResponseWriter, r *http.Request) {
	a.postListing(w, r, http.StatusOK, view{}, true)
}

func (a *app) readPost(w http.ResponseWriter, r *http.Request) {
	item, err := a.publicPost(r.Context(), r.PathValue("slug"))
	if errors.Is(err, sql.ErrNoRows) {
		a.render(w, http.StatusNotFound, "missing", view{Title: "文章未找到"})
		return
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	article, err := renderMarkdown(item.Markdown)
	if err != nil {
		a.internalError(w, err)
		return
	}
	files, err := a.postAttachments(r.Context(), item)
	if err != nil {
		a.internalError(w, err)
		return
	}
	files = slices.DeleteFunc(files, func(file attachment) bool { return file.Inline })
	newer, older, err := a.adjacentPosts(r.Context(), item)
	if err != nil {
		a.internalError(w, err)
		return
	}
	data := view{Title: item.Title, Post: item, Article: &article, Attachments: files, Newer: newer, Older: older}
	if a.config.siteURL != "" {
		data.Canonical = a.config.siteURL + "/posts/" + url.PathEscape(item.Slug)
	}
	if a.render(w, http.StatusOK, "post", data) {
		a.recordView(r, "/posts/"+item.Slug)
	}
}

func (a *app) adminPosts(w http.ResponseWriter, r *http.Request) {
	data := view{Title: "文章", Section: "posts"}
	switch a.takeTrashReceipt(w, r) {
	case "trash":
		data.Notice = "文章已移入回收站，可以恢复为草稿。"
	case "purge":
		data.Notice = "文章已永久删除，附件已停止提供下载。"
	}
	a.postListing(w, r, http.StatusOK, data, false)
}

func (a *app) previewPost(w http.ResponseWriter, r *http.Request) {
	source, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMarkdown))
	if err != nil {
		http.Error(w, "无法读取正文，请检查文件大小。", http.StatusBadRequest)
		return
	}
	article, err := renderMarkdown(string(source))
	if err != nil {
		a.internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(article.Content)
}

func (a *app) historyPage(w http.ResponseWriter, r *http.Request) {
	id, ok := positiveID(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	item, versions, err := a.postHistory(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	a.render(w, http.StatusOK, "history", view{Title: "历史版本", Section: "posts", Post: item,
		Posts: versions, ListQuery: querySuffix(a.listingParams(r, false))})
}

func (a *app) editPost(w http.ResponseWriter, r *http.Request) {
	data := view{Title: "新建文章", Section: "posts", Zone: a.zone.String(), ListQuery: querySuffix(a.listingParams(r, false))}
	if r.PathValue("id") != "" {
		id, ok := positiveID(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		item, err := a.getPost(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			a.internalError(w, err)
			return
		}
		data.Title, data.Post = "编辑文章", item
		data.Form = postInput{ID: item.ID, Revision: item.Revision, Title: editableTitle(item.Title), Slug: item.Slug, Markdown: item.Markdown}
		if item.Status == "scheduled" {
			data.Schedule = item.PublishAt.In(a.zone).Format("2006-01-02T15:04")
		}
		if raw := r.PathValue("revision"); raw != "" {
			revision, valid := positiveID(raw)
			if !valid {
				http.NotFound(w, r)
				return
			}
			old, err := a.postVersion(r.Context(), item.ID, revision)
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, "此版本已不可用，请返回历史版本列表查看。", http.StatusNotFound)
				return
			}
			if err != nil {
				a.internalError(w, err)
				return
			}
			// Load old text without mutating the article. Keep the current revision
			// for conflict detection, and the live attachment set and schedule.
			data.Title, data.SourceRevision = "恢复文稿", old.Revision
			data.Form.Title, data.Form.Slug, data.Form.Markdown = editableTitle(old.Title), old.Slug, old.Markdown
		} else if data.Form.Title != item.Title {
			data.Notice = "旧版标题已整理为单行，请核对。保存后才会更新原文。"
		} else if r.URL.Query().Get("saved") == "1" {
			data.Notice = "文章已保存。"
		} else if a.takeTrashReceipt(w, r) == "restore" && item.Status == "draft" {
			data.Notice = "文章已恢复为草稿。请检查内容和附件后再发布。"
		}
	}
	a.renderEditor(w, r, http.StatusOK, data)
}

func postError(err error) (int, bool) {
	var invalid validationError
	switch {
	case errors.As(err, &invalid):
		return http.StatusUnprocessableEntity, true
	case errors.Is(err, errPostChanged), errors.Is(err, errSlugTaken):
		return http.StatusConflict, true
	default:
		return 0, false
	}
}

type saveProblem struct {
	Message  string `json:"error"`
	Conflict bool   `json:"conflict"`
	WentLive bool   `json:"wentLive,omitempty"`
	TrashURL string `json:"trashURL,omitempty"`
	UploadID string `json:"uploadID,omitempty"`
}

// Only offer to open the latest version if it still exists in the editor.
// An old tab can outlive both moving the post to trash and a permanent purge.
func (a *app) editorProblem(r *http.Request, id int64, cause error) (saveProblem, error) {
	problem := saveProblem{Message: cause.Error(), WentLive: errors.Is(cause, errWentLive)}
	var reserved trashedSlug
	var upload *invalidUploadError
	var trashSlug string
	switch {
	case errors.Is(cause, errPostChanged):
		var slug string
		var trashed bool
		err := a.db.QueryRowContext(r.Context(), "SELECT slug, trashed_at IS NOT NULL FROM posts WHERE id = ?", id).Scan(&slug, &trashed)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			problem.Message = "原文章已不存在。请复制或下载当前文稿，保留未保存的修改。"
		case err != nil:
			return problem, err
		case trashed:
			problem.Message = "文章已移入回收站。请先保留当前文稿，恢复文章后再合并修改。"
			trashSlug = slug
		default:
			problem.Conflict = true
			problem.Message = "文章已有新版本。请对照最新版本合并修改，再从新标签页保存。"
		}
		if len(r.PostForm["add_file"]) > 0 {
			problem.Message += "复制正文不会带上待保存的文件。请先点击下方文件名下载原件，合并时重新上传并替换图片链接。"
		}
	case errors.As(cause, &reserved):
		trashSlug = string(reserved)
	case errors.As(cause, &upload):
		problem.UploadID = upload.ID
	}
	if trashSlug != "" {
		problem.TrashURL = "/admin/" + querySuffix(url.Values{"status": {"trash"}, "q": {"/posts/" + trashSlug}})
	}
	return problem, nil
}

func (a *app) submitPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "无法读取表单。", http.StatusBadRequest)
		return
	}
	form := r.PostForm
	id, idErr := strconv.ParseInt(form.Get("id"), 10, 64)
	revision, revErr := strconv.ParseInt(form.Get("revision"), 10, 64)
	if idErr != nil || revErr != nil {
		http.Error(w, "文章 ID 或版本无效。", http.StatusBadRequest)
		return
	}
	// Form submission can expand line endings to CRLF. Apply the same byte
	// limit to the editor text that the preview and Markdown import use.
	input := postInput{
		ID: id, Revision: revision, Title: form.Get("title"), Slug: form.Get("slug"), fromEditor: true,
		Markdown: editorText(form.Get("markdown")), Publication: form.Get("publication"),
	}
	input.checkScheduled = form.Get("check_scheduled") == "1" &&
		(input.Publication == "keep" || input.Publication == "schedule")
	schedule := form.Get("schedule")
	if ts, err := time.ParseInLocation("2006-01-02T15:04", schedule, a.zone); err == nil && ts.Format("2006-01-02T15:04") == schedule {
		input.Schedule = ts.Format(time.RFC3339)
	}
	// MCP allows an omitted action. The web form must identify one button.
	var item post
	var err error
	if len(form["publication"]) != 1 || input.Publication == "" {
		err = validationError("无法识别保存操作，修改未提交。请使用对应的保存或发布按钮。")
	} else {
		item, err = a.savePostWithFiles(r.Context(), input, form["add_file"], form["remove_file"])
	}
	filters := a.listingParams(r, false)
	// Only the enhanced editor opts in. Keep the plain HTML form usable without JS.
	jsonReply := r.Header.Get("Accept") == "application/json"
	if err != nil {
		code, known := postError(err)
		if !known {
			a.internalError(w, err)
			return
		}
		problem, problemErr := a.editorProblem(r, id, err)
		if problemErr != nil {
			a.internalError(w, problemErr)
			return
		}
		if jsonReply {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(problem)
			return
		}
		var sourceRevision int64
		if id > 0 {
			item, _ = a.getPost(r.Context(), id)
			// Preserve the recovery warning across plain HTML validation errors.
			// Only the actual post revision above controls the write.
			if source, ok := positiveID(form.Get("source_revision")); ok && source < revision && item.ID == id {
				sourceRevision = source
			}
		}
		a.renderEditor(w, r, code, view{Title: "保存文章", Section: "posts", Error: problem.Message, ListQuery: querySuffix(filters),
			Post: item, Form: input, SourceRevision: sourceRevision, Schedule: schedule, Zone: a.zone.String()})
		return
	}
	filters.Set("saved", "1")
	editURL := "/admin/posts/" + strconv.FormatInt(item.ID, 10) + querySuffix(filters)
	if jsonReply {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id": strconv.FormatInt(item.ID, 10), "revision": strconv.FormatInt(item.Revision, 10),
			"title": item.Title, "slug": item.Slug, "status": item.Status, "editURL": editURL,
		})
		return
	}
	http.Redirect(w, r, editURL, http.StatusSeeOther)
}

func (a *app) importPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(maxMarkdownFile + (32 << 10)); err != nil {
		a.postListing(w, r, http.StatusBadRequest, view{Title: "文章", Section: "posts", Error: "无法读取文件，请检查格式和大小。"}, false)
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, info, err := r.FormFile("file")
	if err != nil {
		a.postListing(w, r, http.StatusBadRequest, view{Title: "文章", Section: "posts", Error: "请选择要导入的 Markdown 文件。"}, false)
		return
	}
	defer file.Close()
	text, err := io.ReadAll(io.LimitReader(file, maxMarkdownFile+1))
	if err != nil {
		a.internalError(w, err)
		return
	}
	input, err := parseMarkdown(info.Filename, string(text))
	if err != nil {
		a.postListing(w, r, http.StatusUnprocessableEntity, view{Title: "文章", Section: "posts", Error: err.Error()}, false)
		return
	}
	data := view{Title: "导入文章", Section: "posts", Form: input, ListQuery: querySuffix(a.listingParams(r, false)),
		Zone: a.zone.String(), Notice: "Markdown 已解析。检查内容后保存为草稿或发布。"}
	if input.Slug != "" && !validSlug(input.Slug) {
		data.Notice = ""
		data.Error = "文稿已恢复，请修正或清空链接别名后再保存。"
	}
	a.render(w, http.StatusOK, "edit", data)
}

// Match same-site article and sharing URLs, including percent-encoded paths.
func (a *app) blogPath(value, host string) (string, bool) {
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.Opaque != "" {
		return "", false
	}
	if u.Host != "" || u.Scheme != "" {
		// A site admin can be signed in through a different host from the public blog.
		canonical := strings.EqualFold(u.Scheme+"://"+u.Host, a.config.siteURL)
		if (u.Scheme != "http" && u.Scheme != "https") || (!strings.EqualFold(u.Host, host) && !canonical) {
			return "", false
		}
		if u.Path == "" {
			return "/", true
		}
	}
	if u.Path == "/" {
		return "/", true
	}
	if _, ok := permalinkID(u.Path); ok {
		return u.Path, true
	}
	slug, ok := strings.CutPrefix(u.Path, "/posts/")
	if !ok || !validSlug(slug) {
		return "", false
	}
	return u.Path, true
}

func (a *app) traffic(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	data := view{Title: "访问统计", Section: "traffic",
		FilterIP: strings.TrimSpace(params.Get("ip")), FilterPath: strings.TrimSpace(params.Get("path"))}
	if data.FilterIP != "" {
		if address, err := netip.ParseAddr(data.FilterIP); err == nil && address.Zone() == "" {
			data.FilterIP = address.Unmap().String()
		} else {
			data.Error = "请输入完整的 IPv4 或 IPv6 地址。"
		}
	}
	if data.FilterPath != "" {
		path, ok := a.blogPath(data.FilterPath, r.Host)
		if !ok {
			data.Error = "请输入 /、/posts/文章别名、/p/文章编号或本站的完整文章链接。"
		} else if id, shared := permalinkID(path); shared {
			// Visits are recorded on the destination page, never on the redirect.
			var slug string
			err := a.db.QueryRowContext(r.Context(), "SELECT slug FROM posts WHERE id = ?", id).Scan(&slug)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				data.Error = "找不到对应文章，请用访问时的文章路径查询。"
			case err != nil:
				a.internalError(w, err)
				return
			default:
				data.FilterPath = "/posts/" + slug
			}
		} else {
			data.FilterPath = path
		}
	}
	if data.Error != "" {
		a.render(w, http.StatusBadRequest, "traffic", data)
		return
	}
	stats, visits, err := a.trafficReport(r.Context(), data.FilterIP, data.FilterPath)
	if err != nil {
		a.internalError(w, err)
		return
	}
	data.Stats, data.Visits = stats, visits
	a.render(w, http.StatusOK, "traffic", data)
}

func (a *app) renderAgents(w http.ResponseWriter, r *http.Request, code int, data view) {
	agents, err := a.listAgents(r.Context())
	if err != nil {
		a.internalError(w, err)
		return
	}
	data.Title, data.Section, data.Agents = "Agent 管理", "agents", agents
	// The URL identifies a token. Only its stored state can confirm revocation.
	if id := r.URL.Query().Get("revoked"); r.Method == http.MethodGet && id != "" {
		for _, item := range agents {
			if item.RevokedAt != nil && strconv.FormatInt(item.ID, 10) == id {
				data.Notice = "「" + item.Name + "」的令牌 #" + id + " 已撤销。"
				break
			}
		}
	}
	a.render(w, code, "agents", data)
}

func (a *app) agentPage(w http.ResponseWriter, r *http.Request) {
	a.renderAgents(w, r, http.StatusOK, view{})
}

func (a *app) issueAgent(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || len(r.PostForm["name"]) > 1 || len(r.PostForm["permission"]) > 1 {
		a.renderAgents(w, r, http.StatusUnprocessableEntity, view{Error: "无法读取令牌申请，请核对后重新提交。"})
		return
	}
	receipt, err := a.createAgent(r.Context(), r.PostForm.Get("name"), r.PostForm.Get("permission"))
	if err != nil {
		var invalid validationError
		if errors.As(err, &invalid) {
			a.renderAgents(w, r, http.StatusUnprocessableEntity, view{Error: err.Error()})
		} else {
			a.internalError(w, err)
		}
		return
	}
	a.renderAgents(w, r, http.StatusCreated, view{Receipt: &receipt})
}

func (a *app) revokeAgent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.NotFound(w, r)
		return
	}
	err = a.db.QueryRowContext(r.Context(), "UPDATE agents SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ? RETURNING id",
		a.now().Unix(), id).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.internalError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/agents?revoked="+strconv.FormatInt(id, 10), http.StatusSeeOther)
}
