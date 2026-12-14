package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type agentPermissionKey struct{}

func (a *app) mcpHandler() http.Handler {
	read := a.mcpServer(false)
	write := a.mcpServer(true)
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		if r.Context().Value(agentPermissionKey{}) == "write" {
			return write
		}
		return read
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(token, "ab_") {
			unauthorizedAgent(w)
			return
		}
		var permission string
		err := a.db.QueryRowContext(r.Context(), "SELECT permission FROM agents WHERE digest = ? AND revoked_at IS NULL",
			tokenDigest(token)).Scan(&permission)
		if errors.Is(err, sql.ErrNoRows) {
			unauthorizedAgent(w)
			return
		}
		if err != nil {
			a.internalError(w, err)
			return
		}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), agentPermissionKey{}, permission)))
	})
}

func unauthorizedAgent(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="AirBlog"`)
	http.Error(w, "A valid AirBlog agent token is required.", http.StatusUnauthorized)
}

type mcpPage struct {
	Page int `json:"page,omitempty" jsonschema:"Page number, starting at 1."`
}

type mcpPosts struct {
	Posts    []post `json:"posts"`
	NextPage int    `json:"next_page,omitempty"`
}

type mcpPostID struct {
	ID int64 `json:"id"`
}

type mcpImport struct {
	Filename string `json:"filename" jsonschema:"Name ending in .md or .markdown."`
	Markdown string `json:"markdown"`
}

type mcpPublication struct {
	ID       int64  `json:"id"`
	Revision int64  `json:"revision" jsonschema:"Current revision from get_post."`
	Action   string `json:"action" jsonschema:"draft, publish, or schedule."`
	Schedule string `json:"schedule,omitempty" jsonschema:"Future time in RFC 3339 for schedule."`
}

func toolError(err error) error {
	if err == nil {
		return nil
	}
	if _, known := postError(err); known {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("post not found")
	}
	slog.Error("AirBlog MCP", "error", err)
	return errors.New("AirBlog could not complete this operation")
}

func (a *app) mcpServer(write bool) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "AirBlog", Version: "0.1.0"}, &mcp.ServerOptions{
		Instructions: "Use list_posts to discover posts and get_post for markdown and the current revision. Save new material as a draft unless asked to publish or schedule it. Scheduled timestamps use RFC 3339. Refresh the post before retrying a revision conflict.",
	})
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(server, &mcp.Tool{Name: "list_posts", Description: "List blog posts and their publication states, including drafts.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, input mcpPage) (*mcp.CallToolResult, mcpPosts, error) {
			page := input.Page
			if page == 0 {
				page = 1
			}
			if page < 1 || page > 10000 {
				return nil, mcpPosts{}, errors.New("page must be between 1 and 10000")
			}
			items, more, err := a.listPosts(ctx, page, postFilter{})
			result := mcpPosts{Posts: items}
			if more && page < 10000 {
				result.NextPage = page + 1
			}
			return nil, result, toolError(err)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "get_post", Description: "Read a post, its Markdown and current revision by ID.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, input mcpPostID) (*mcp.CallToolResult, post, error) {
			item, err := a.getPost(ctx, input.ID)
			return nil, item, toolError(err)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "site_stats", Description: "Read site and top-page view counts and distinct IP counts over the last 30 days.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, siteStats, error) {
			stats, err := a.visitStats(ctx)
			return nil, stats, toolError(err)
		})
	if !write {
		return server
	}
	mcp.AddTool(server, &mcp.Tool{Name: "save_post", Description: "Create a draft or replace the title, slug and Markdown of an existing article."},
		func(ctx context.Context, _ *mcp.CallToolRequest, input postInput) (*mcp.CallToolResult, post, error) {
			item, err := a.savePost(ctx, input)
			return nil, item, toolError(err)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "import_markdown", Description: "Parse a Markdown document and save it as a new draft."},
		func(ctx context.Context, _ *mcp.CallToolRequest, input mcpImport) (*mcp.CallToolResult, post, error) {
			fields, err := parseMarkdown(input.Filename, input.Markdown)
			if err != nil {
				return nil, post{}, toolError(err)
			}
			item, err := a.savePost(ctx, fields)
			return nil, item, toolError(err)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "set_publication", Description: "Publish, schedule, or return a post to draft while preserving its content."},
		func(ctx context.Context, _ *mcp.CallToolRequest, input mcpPublication) (*mcp.CallToolResult, post, error) {
			if input.Action != "draft" && input.Action != "publish" && input.Action != "schedule" {
				return nil, post{}, errors.New("publication action must be draft, publish, or schedule")
			}
			item, err := a.getPost(ctx, input.ID)
			if err != nil {
				return nil, post{}, toolError(err)
			}
			item, err = a.savePost(ctx, postInput{ID: item.ID, Revision: input.Revision,
				Title: item.Title, Slug: item.Slug, Markdown: item.Markdown, Publication: input.Action, Schedule: input.Schedule})
			return nil, item, toolError(err)
		})
	return server
}
