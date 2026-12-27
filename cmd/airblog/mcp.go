package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (a *app) mcpHandler() http.Handler {
	handlers := make(map[string]http.Handler)
	for _, permission := range agentPermissions {
		server := a.mcpServer(permission)
		handlers[permission] = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
			return server
		}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	}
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
		handler := handlers[permission]
		if handler == nil {
			unauthorizedAgent(w)
			return
		}
		handler.ServeHTTP(w, r)
	})
}

func unauthorizedAgent(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="AirBlog"`)
	http.Error(w, "A valid AirBlog agent token is required.", http.StatusUnauthorized)
}

type mcpPage struct {
	Page   int    `json:"page,omitempty" jsonschema:"Page number, starting at 1."`
	Query  string `json:"query,omitempty" jsonschema:"Title or slug fragment, or an exact /p/<id> or /posts/<slug> path. Up to 150 characters after trimming."`
	Status string `json:"status,omitempty" jsonschema:"Filter by published, draft, or scheduled. Omit or leave empty for all states."`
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

// Changing visibility must also work for older posts whose metadata no
// longer meets the editor's validation rules. Never rewrite their content.
func (a *app) setPublication(ctx context.Context, input mcpPublication) (post, error) {
	if input.Action != "draft" && input.Action != "publish" && input.Action != "schedule" {
		return post{}, validationError("publication action must be draft, publish, or schedule")
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return post{}, err
	}
	defer tx.Rollback()
	now := a.now()
	published, err := publicationTime(input.Action, input.Schedule, now)
	if err != nil {
		return post{}, err
	}
	item, err := scanPost(tx.QueryRowContext(ctx, "UPDATE posts SET "+updatePublication+postColumns,
		input.Action, input.Action, now.Unix(), published, now.Unix(), input.ID, input.Revision), now)
	if errors.Is(err, sql.ErrNoRows) {
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM posts WHERE id = ? AND trashed_at IS NULL", input.ID).Scan(&exists); err != nil {
			return post{}, err
		}
		return post{}, errPostChanged
	}
	if err != nil {
		return post{}, err
	}
	return a.commitPost(tx, item, input.Action)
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

func (a *app) mcpServer(permission string) *mcp.Server {
	access := "This token is read-only."
	switch permission {
	case "draft":
		access = "You can create, import and edit drafts only. You cannot edit scheduled or published posts or change publication status."
	case "write":
		access = "Save new material as a draft unless asked to publish or schedule it. Scheduled timestamps use RFC 3339."
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "AirBlog", Version: "0.1.0"}, &mcp.ServerOptions{
		Instructions: access + " Use list_posts to discover posts and get_post for Markdown and the current revision. Refresh the post before retrying a revision conflict.",
	})
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(server, &mcp.Tool{Name: "list_posts", Description: "List posts including drafts. Filter by title, slug or exact article path and publication state. To continue, pass next_page as page with the same filters.", Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, input mcpPage) (*mcp.CallToolResult, mcpPosts, error) {
			page := input.Page
			if page == 0 {
				page = 1
			}
			if page < 1 || page > 10000 {
				return nil, mcpPosts{}, errors.New("page must be between 1 and 10000")
			}
			filter := postFilter{Query: strings.TrimSpace(input.Query), Status: input.Status}
			if utf8.RuneCountInString(filter.Query) > 150 {
				return nil, mcpPosts{}, errors.New("query must be at most 150 characters")
			}
			switch filter.Status {
			case "", "published", "draft", "scheduled":
			default:
				return nil, mcpPosts{}, errors.New("status must be empty, published, draft, or scheduled")
			}
			items, more, err := a.listPosts(ctx, page, filter)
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
	if permission != "write" && permission != "draft" {
		return server
	}
	description := "Create a draft or replace an article's title and Markdown."
	if permission == "draft" {
		description = "Create or edit drafts only. Omit publication or use keep or draft. Omit schedule. Scheduled and published posts cannot be edited."
	}
	save := func(ctx context.Context, input postInput) (*mcp.CallToolResult, post, error) {
		input.draftOnly = permission == "draft"
		item, err := a.savePost(ctx, input)
		return nil, item, toolError(err)
	}
	mcp.AddTool(server, &mcp.Tool{Name: "save_post", Description: description + " On edits, omit slug to keep the existing URL."},
		func(ctx context.Context, _ *mcp.CallToolRequest, input postInput) (*mcp.CallToolResult, post, error) {
			return save(ctx, input)
		})
	mcp.AddTool(server, &mcp.Tool{Name: "import_markdown", Description: "Parse a Markdown document and save it as a new draft."},
		func(ctx context.Context, _ *mcp.CallToolRequest, input mcpImport) (*mcp.CallToolResult, post, error) {
			fields, err := parseMarkdown(input.Filename, input.Markdown)
			if err != nil {
				return nil, post{}, toolError(err)
			}
			return save(ctx, fields)
		})
	if permission != "write" {
		return server
	}
	mcp.AddTool(server, &mcp.Tool{Name: "set_publication", Description: "Publish, schedule, or return a post to draft while preserving its content."},
		func(ctx context.Context, _ *mcp.CallToolRequest, input mcpPublication) (*mcp.CallToolResult, post, error) {
			item, err := a.setPublication(ctx, input)
			return nil, item, toolError(err)
		})
	return server
}
