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
	"strconv"
	"strings"
	"time"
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
	Archive                       bool
	Query, Status                 string
	Year                          int
	Content                       template.HTML
	Form                          postInput
	Attachments                   []attachment
	Schedule, Zone                string
	Prev, Next                    string
	Stats                         siteStats
	Visits                        []visit
	FilterIP, FilterPath          string
	Agents                        []agent
	AgentToken                    string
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
	mux.HandleFunc("GET /downloads/{id}", a.requireVisit(a.downloadAttachment))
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
		a.render(w, http.StatusOK, "login", view{Title: "登录"})
	})
	mux.HandleFunc("POST /admin/login", a.login)
	mux.HandleFunc("POST /admin/logout", a.requireAdmin(a.logout))
	mux.HandleFunc("GET /admin/{$}", a.requireAdmin(a.adminPosts))
	mux.HandleFunc("GET /admin/posts/new", a.requireAdmin(a.editPost))
	mux.HandleFunc("GET /admin/posts/{id}", a.requireAdmin(a.editPost))
	mux.HandleFunc("POST /admin/posts/save", a.requireAdmin(a.submitPost))
	mux.HandleFunc("POST /admin/posts/import", a.requireAdmin(a.importPost))
	mux.HandleFunc("POST /admin/posts/preview", a.requireAdmin(a.previewPost))
	mux.HandleFunc("POST /admin/attachments", a.requireAdmin(a.startAttachment))
	mux.HandleFunc("POST /admin/attachments/{id}", a.requireAdmin(a.writeAttachment))
	mux.HandleFunc("DELETE /admin/attachments/{id}", a.requireAdmin(a.cancelAttachment))
	mux.HandleFunc("GET /admin/attachments/{id}", a.requireAdmin(a.adminDownload))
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
				maxBody = maxMarkdown + (32 << 10)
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
		"attachmentLimit": func() int64 { return maxAttachmentSize },
		"date":            func(t time.Time) string { return t.In(a.zone).Format("2006 年 01 月 02 日") },
		"stamp":           func(t time.Time) string { return t.In(a.zone).Format("2006-01-02 15:04") },
		"status": func(s string) string {
			return map[string]string{"draft": "草稿", "scheduled": "定时发布", "published": "已发布"}[s]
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

func (a *app) postListing(w http.ResponseWriter, r *http.Request, code int, data view, public bool) {
	params := r.URL.Query()
	page := pageNumber(params.Get("page"))
	data.Query = strings.TrimSpace(params.Get("q"))
	if len([]rune(data.Query)) > 150 {
		http.Error(w, "搜索词不能超过 150 个字符。", http.StatusBadRequest)
		return
	}
	data.Archive = public && params.Get("archive") == "1"
	if !public {
		switch status := params.Get("status"); status {
		case "published", "scheduled", "draft":
			data.Status = status
		}
	}
	items, more, err := a.listPosts(r.Context(), page, postFilter{Public: public, Query: data.Query, Status: data.Status})
	if err != nil {
		a.internalError(w, err)
		return
	}
	pageLink := func(number int) string {
		values := url.Values{"page": {strconv.Itoa(number)}}
		if data.Query != "" {
			values.Set("q", data.Query)
		}
		if data.Status != "" {
			values.Set("status", data.Status)
		}
		if data.Archive {
			values.Set("archive", "1")
		}
		if public {
			return "/?" + values.Encode()
		}
		return "/admin/?" + values.Encode()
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
		switch {
		case data.Query != "":
			data.Title = "搜索结果"
		case data.Archive:
			data.Title = "文章归档"
		case page == 1 && len(items) > 0:
			data.Featured, items = &items[0], items[1:]
			data.Featured.summarize()
		}
		if !data.Archive {
			defaults := []string{"/assets/notebook.webp", "/assets/assistant.webp"}
			for i := range items {
				items[i].summarize()
				if items[i].Cover == "" && i < len(defaults) {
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
	body, err := renderMarkdown(item.Markdown)
	if err != nil {
		a.internalError(w, err)
		return
	}
	files, err := a.postAttachments(r.Context(), item)
	if err != nil {
		a.internalError(w, err)
		return
	}
	if a.render(w, http.StatusOK, "post", view{Title: item.Title, Post: item, Content: body, Attachments: files}) {
		a.recordView(r, "/posts/"+item.Slug)
	}
}

func (a *app) adminPosts(w http.ResponseWriter, r *http.Request) {
	a.postListing(w, r, http.StatusOK, view{Title: "文章", Section: "posts"}, false)
}

func (a *app) previewPost(w http.ResponseWriter, r *http.Request) {
	source, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMarkdown))
	if err != nil {
		http.Error(w, "无法读取正文，请检查文件大小。", http.StatusBadRequest)
		return
	}
	body, err := renderMarkdown(string(source))
	if err != nil {
		a.internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func (a *app) editPost(w http.ResponseWriter, r *http.Request) {
	data := view{Title: "新建文章", Section: "posts", Zone: a.zone.String()}
	if r.PathValue("id") != "" {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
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
		data.Form = postInput{ID: item.ID, Revision: item.Revision, Title: item.Title, Slug: item.Slug, Markdown: item.Markdown}
		if item.Status == "scheduled" {
			data.Schedule = item.PublishAt.In(a.zone).Format("2006-01-02T15:04")
		}
		if r.URL.Query().Get("saved") == "1" {
			data.Notice = "文章已保存。"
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
	input := postInput{ID: id, Revision: revision, Title: form.Get("title"), Slug: form.Get("slug"), Markdown: form.Get("markdown"), Publication: form.Get("publication")}
	schedule := form.Get("schedule")
	if ts, err := time.ParseInLocation("2006-01-02T15:04", schedule, a.zone); err == nil && ts.Format("2006-01-02T15:04") == schedule {
		input.Schedule = ts.Format(time.RFC3339)
	}
	item, err := a.savePostWithFiles(r.Context(), input, form["add_file"], form["remove_file"])
	if err != nil {
		if code, known := postError(err); known {
			if id > 0 {
				item, _ = a.getPost(r.Context(), id)
			}
			a.renderEditor(w, r, code, view{Title: "保存文章", Section: "posts", Error: err.Error(),
				Post: item, Form: input, Schedule: schedule, Zone: a.zone.String()})
		} else {
			a.internalError(w, err)
		}
		return
	}
	http.Redirect(w, r, "/admin/posts/"+strconv.FormatInt(item.ID, 10)+"?saved=1", http.StatusSeeOther)
}

func (a *app) importPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(maxMarkdown + (32 << 10)); err != nil {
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
	text, err := io.ReadAll(io.LimitReader(file, maxMarkdown+1))
	if err != nil {
		a.internalError(w, err)
		return
	}
	input, err := parseMarkdown(info.Filename, string(text))
	if err != nil {
		a.postListing(w, r, http.StatusUnprocessableEntity, view{Title: "文章", Section: "posts", Error: err.Error()}, false)
		return
	}
	a.render(w, http.StatusOK, "edit", view{Title: "导入文章", Section: "posts", Form: input,
		Zone: a.zone.String(), Notice: "Markdown 已解析。检查内容后保存为草稿或发布。"})
}

func (a *app) traffic(w http.ResponseWriter, r *http.Request) {
	ip, path := strings.TrimSpace(r.URL.Query().Get("ip")), strings.TrimSpace(r.URL.Query().Get("path"))
	if address, err := netip.ParseAddr(ip); err == nil {
		ip = address.Unmap().String()
	}
	stats, err := a.visitStats(r.Context())
	if err != nil {
		a.internalError(w, err)
		return
	}
	visits, err := a.recentVisits(r.Context(), ip, path)
	if err != nil {
		a.internalError(w, err)
		return
	}
	a.render(w, http.StatusOK, "traffic", view{Title: "访问统计", Section: "traffic", Stats: stats,
		Visits: visits, FilterIP: ip, FilterPath: path})
}

func (a *app) renderAgents(w http.ResponseWriter, r *http.Request, code int, data view) {
	agents, err := a.listAgents(r.Context())
	if err != nil {
		a.internalError(w, err)
		return
	}
	data.Title, data.Section, data.Agents = "Agent 管理", "agents", agents
	a.render(w, code, "agents", data)
}

func (a *app) agentPage(w http.ResponseWriter, r *http.Request) {
	a.renderAgents(w, r, http.StatusOK, view{})
}

func (a *app) issueAgent(w http.ResponseWriter, r *http.Request) {
	token, err := a.createAgent(r.Context(), r.PostFormValue("name"), r.PostFormValue("permission"))
	if err != nil {
		var invalid validationError
		if errors.As(err, &invalid) {
			a.renderAgents(w, r, http.StatusUnprocessableEntity, view{Error: err.Error()})
		} else {
			a.internalError(w, err)
		}
		return
	}
	a.renderAgents(w, r, http.StatusCreated, view{AgentToken: token})
}

func (a *app) revokeAgent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.NotFound(w, r)
		return
	}
	if _, err := a.db.ExecContext(r.Context(), "UPDATE agents SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL", a.now().Unix(), id); err != nil {
		a.internalError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/agents", http.StatusSeeOther)
}
