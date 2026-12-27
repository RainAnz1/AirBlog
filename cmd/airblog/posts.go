package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	maxMarkdown = 512 << 10
	pageSize    = 30
	lineBreaks  = "\x00\r\n\v\f\u0085\u2028\u2029"
)

type post struct {
	ID        int64      `json:"id"`
	Title     string     `json:"title"`
	Slug      string     `json:"slug"`
	Markdown  string     `json:"markdown,omitempty"`
	PublishAt *time.Time `json:"publish_at,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
	Revision  int64      `json:"revision"`
	Status    string     `json:"status"`
	Excerpt   string     `json:"-"`
	Cover     string     `json:"-"`
}

type postInput struct {
	ID          int64  `json:"id,omitempty" jsonschema:"Article ID when editing. Omit for a new draft."`
	Revision    int64  `json:"revision,omitempty" jsonschema:"Current revision from get_post. Required when editing."`
	Title       string `json:"title"`
	Slug        string `json:"slug,omitempty" jsonschema:"Omit or leave blank to keep the existing URL when editing or generate one from the title when creating a post."`
	Markdown    string `json:"markdown"`
	Publication string `json:"publication,omitempty" jsonschema:"keep (default) or draft. Only publishing agents may also use publish or schedule."`
	Schedule    string `json:"schedule,omitempty" jsonschema:"For publishing agents only. Scheduled time in RFC 3339 with an explicit offset."`

	// In the editor, clearing the slug explicitly asks for a new one.
	// MCP clients may omit it when replacing an article's content.
	fromEditor bool
	// A scheduled article can go live without a revision change. The web
	// editor requests a warning before saving over that newly public version.
	checkScheduled bool
	// Set by the authenticated MCP handler, never by the caller.
	draftOnly bool
}

var (
	slugPattern    = regexp.MustCompile(`^[\p{L}\p{N}]+(-[\p{L}\p{N}]+)*$`)
	errPostChanged = errors.New("文章已经被其他操作更新，请重新打开后再保存")
	errSlugTaken   = errors.New("这个链接别名已被使用，请换一个")
	errWentLive    = validationError("原定发布时间已到，请确认文章的公开状态后再保存")
)

type validationError string

func (e validationError) Error() string { return string(e) }

type trashedSlug string

func (e trashedSlug) Error() string { return "回收站中的文章保留了这个链接别名，请更换别名或恢复原文。" }
func (e trashedSlug) Unwrap() error { return errSlugTaken }

func makeSlug(title string) string {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	slug := []rune(strings.Join(words, "-"))
	if len(slug) > 100 {
		slug = slug[:100]
	}
	return strings.TrimRight(string(slug), "-")
}

func validSingleLine(value string, limit int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit &&
		!strings.ContainsAny(value, lineBreaks)
}

// Old posts could contain line breaks. A single-line input would silently
// join words on either side, so supply a readable title for review instead.
func editableTitle(title string) string {
	if !strings.ContainsAny(title, lineBreaks) {
		return title
	}
	return strings.Join(strings.Fields(strings.ReplaceAll(title, "\x00", " ")), " ")
}

func validSlug(slug string) bool {
	return utf8.RuneCountInString(slug) <= 100 && slugPattern.MatchString(slug)
}

// A textarea normalizes line endings even when nothing was edited. Keep
// the original bytes of an untouched post written by another client.
func editorText(body string) string {
	if !strings.ContainsRune(body, '\r') {
		return body
	}
	return strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
}

func (input postInput) matches(current post) bool {
	return input.Title == current.Title && input.Slug == current.Slug && input.Markdown == current.Markdown
}

func preparePost(input postInput) (postInput, error) {
	input.Title = strings.TrimSpace(input.Title)
	if !validSingleLine(input.Title, 150) {
		return input, validationError("标题需为单行文字，长度为 1–150 个字符")
	}
	input.Slug = strings.ToLower(strings.TrimSpace(input.Slug))
	keepSlug := input.ID > 0 && !input.fromEditor && input.Slug == ""
	if !keepSlug && input.Slug == "" {
		input.Slug = makeSlug(input.Title)
	}
	switch {
	case !keepSlug && !validSlug(input.Slug):
		return input, validationError("链接别名需要 1–100 个字符，使用文字、数字或连字符")
	case len(input.Markdown) > maxMarkdown || !utf8.ValidString(input.Markdown):
		return input, validationError("正文必须是 UTF-8，且不超过 512 KiB")
	case input.ID < 0 || (input.ID > 0 && input.Revision < 1):
		return input, validationError("编辑现有文章时需要提供当前版本")
	}
	if input.Publication == "" {
		input.Publication = "keep"
	}
	if input.draftOnly {
		if (input.Publication != "keep" && input.Publication != "draft") || input.Schedule != "" {
			return input, validationError("仅草稿权限不能发布或定时发布文章")
		}
		input.Publication = "keep"
	}
	return input, nil
}

func publicationTime(action, schedule string, now time.Time) (*int64, error) {
	switch action {
	case "keep", "draft":
		return nil, nil
	case "publish":
		stamp := now.Unix()
		return &stamp, nil
	case "schedule":
		scheduled, err := time.Parse(time.RFC3339, schedule)
		if err != nil || scheduled.Unix() <= now.Unix() {
			return nil, validationError("请选择未来的发布时间")
		}
		stamp := scheduled.Unix()
		return &stamp, nil
	default:
		return nil, validationError("未知的发布操作")
	}
}

type scanner interface{ Scan(...any) error }

func scanPost(row scanner, now time.Time) (post, error) {
	var item post
	var published sql.NullInt64
	var updated int64
	err := row.Scan(&item.ID, &item.Title, &item.Slug, &item.Markdown, &published, &updated, &item.Revision)
	if err != nil {
		return item, err
	}
	item.UpdatedAt = time.Unix(updated, 0).UTC()
	item.Status = "draft"
	if published.Valid {
		stamp := time.Unix(published.Int64, 0).UTC()
		item.PublishAt = &stamp
		item.Status = "published"
		if stamp.After(now) {
			item.Status = "scheduled"
		}
	}
	return item, nil
}

const (
	postColumns = "id, title, slug, markdown, publish_at, updated_at, revision"
	// A content save already has the full Markdown in memory.
	savedColumns = "id, title, slug, '', publish_at, updated_at, revision"
	// Publishing an already public post preserves its original date.
	updatePublication = `publish_at = CASE WHEN ? = 'keep' THEN publish_at
		WHEN ? = 'publish' AND publish_at <= ? THEN publish_at ELSE ? END,
		updated_at = ?, revision = revision + 1 WHERE id = ? AND revision = ? AND trashed_at IS NULL RETURNING `
)

func (a *app) getPost(ctx context.Context, id int64) (post, error) {
	return scanPost(a.db.QueryRowContext(ctx, "SELECT "+postColumns+" FROM posts WHERE id = ? AND trashed_at IS NULL", id), a.now())
}

func (a *app) publicPost(ctx context.Context, slug string) (post, error) {
	now := a.now()
	return scanPost(a.db.QueryRowContext(ctx,
		"SELECT "+postColumns+" FROM posts WHERE slug = ? AND publish_at <= ? AND trashed_at IS NULL", slug, now.Unix()), now)
}

type postFilter struct {
	Public, Archive bool
	Query, Status   string
}

func (a *app) listPosts(ctx context.Context, page int, filter postFilter) ([]post, bool, error) {
	now := a.now()
	// Only public listings with excerpts need any Markdown.
	body, order := "''", "updated_at DESC, id DESC"
	if filter.Public {
		if !filter.Archive {
			body = "substr(markdown, 1, 1500)"
		}
		order = "publish_at DESC, id DESC"
		filter.Status = "published"
	}
	query := "SELECT id, title, slug, " + body + ", publish_at, updated_at, revision FROM posts WHERE "
	if filter.Status == "trash" {
		query += "trashed_at IS NOT NULL"
		order = "trashed_at DESC, id DESC"
	} else {
		query += "trashed_at IS NULL"
	}
	var args []any
	switch filter.Status {
	case "published":
		query += " AND publish_at <= ?"
		args = append(args, now.Unix())
	case "scheduled":
		query += " AND publish_at > ?"
		args = append(args, now.Unix())
		order = "publish_at ASC, id ASC"
	case "draft":
		query += " AND publish_at IS NULL"
	}
	if filter.Query != "" {
		id, hasPermalink := permalinkID(filter.Query)
		slug, hasPath := strings.CutPrefix(filter.Query, "/posts/")
		switch {
		case filter.Public:
			query += " AND instr(lower(title), lower(?)) > 0"
			args = append(args, filter.Query)
		case hasPermalink:
			query += " AND id = ?"
			args = append(args, id)
		case hasPath && validSlug(slug):
			query += " AND slug = ?"
			args = append(args, slug)
		default:
			query += " AND (instr(lower(title), lower(?)) > 0 OR instr(slug, ?) > 0)"
			args = append(args, filter.Query, strings.ToLower(filter.Query))
		}
	}
	query += " ORDER BY " + order + " LIMIT ? OFFSET ?"
	args = append(args, pageSize+1, (page-1)*pageSize)
	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	items := make([]post, 0)
	for rows.Next() {
		item, err := scanPost(rows, now)
		if err != nil {
			return nil, false, err
		}
		if filter.Status == "trash" {
			item.Status = "trash"
		}
		items = append(items, item)
	}
	if len(items) > pageSize {
		return items[:pageSize], true, rows.Err()
	}
	return items, false, rows.Err()
}

func (a *app) savePost(ctx context.Context, input postInput) (post, error) {
	return a.savePostWithFiles(ctx, input, nil, nil)
}

func (a *app) savePostWithFiles(ctx context.Context, input postInput, add, remove []string) (post, error) {
	input, err := preparePost(input)
	if err != nil {
		return post{}, err
	}
	files, err := a.pendingFiles(add)
	if err != nil {
		return post{}, err
	}
	contentOnly := input.Publication == "keep" && len(add) == 0 && len(remove) == 0
	if input.ID > 0 && input.fromEditor {
		// Resolve textarea line endings before parsing image references. The
		// UPDATE below still checks this revision if another save intervenes.
		current, err := a.getPost(ctx, input.ID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && current.Revision != input.Revision) {
			return post{}, errPostChanged
		}
		if err != nil {
			return post{}, err
		}
		if editorText(current.Markdown) == input.Markdown {
			input.Markdown = current.Markdown
		}
		if contentOnly && input.matches(current) {
			return current, nil
		}
	}
	// Parse once at save time, outside the transaction, instead of reparsing
	// the entire article for each visitor's individual image requests.
	images := inlineImages(input.Markdown)
	// A failed edit or revision conflict must leave downloads exactly as they were.
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return post{}, err
	}
	defer tx.Rollback()
	// Evaluate times after acquiring the connection. Uploads or a long
	// statistics report may have queued this save past the requested time.
	now := a.now()
	published, err := publicationTime(input.Publication, input.Schedule, now)
	if err != nil {
		return post{}, err
	}
	var scheduledUntil *time.Time
	compareContent := contentOnly && !input.fromEditor
	if input.ID > 0 && (compareContent || input.draftOnly || input.checkScheduled || input.Slug == "") {
		columns := savedColumns
		if compareContent {
			columns = postColumns
		}
		current, err := scanPost(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM posts WHERE id = ? AND revision = ? AND trashed_at IS NULL",
			input.ID, input.Revision), now)
		if errors.Is(err, sql.ErrNoRows) {
			return post{}, errPostChanged
		}
		if err != nil {
			return post{}, err
		}
		if input.draftOnly && current.PublishAt != nil {
			return post{}, validationError("仅草稿权限不能修改已发布或定时发布的文章")
		}
		if input.Slug == "" {
			input.Slug = current.Slug
		}
		if compareContent && input.matches(current) {
			return current, nil
		}
		if input.checkScheduled {
			if current.Status == "published" {
				return post{}, errWentLive
			}
			scheduledUntil = current.PublishAt
		}
	}
	var row *sql.Row
	if input.ID == 0 {
		// SQLite may reuse the highest INTEGER PRIMARY KEY after a purge.
		// Never let an old editor or feed item refer to a different article.
		var id int64
		if err := tx.QueryRowContext(ctx, `UPDATE post_sequence SET last_id =
			MAX(last_id, COALESCE((SELECT MAX(id) FROM posts), 0)) + 1 RETURNING last_id`).Scan(&id); err != nil {
			return post{}, err
		}
		row = tx.QueryRowContext(ctx, `INSERT INTO posts (id, title, slug, markdown, publish_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?) RETURNING `+savedColumns, id, input.Title, input.Slug, input.Markdown, published, now.Unix())
	} else {
		row = tx.QueryRowContext(ctx, "UPDATE posts SET title = ?, slug = ?, markdown = ?, "+updatePublication+savedColumns,
			input.Title, input.Slug, input.Markdown, input.Publication, input.Publication, now.Unix(), published, now.Unix(), input.ID, input.Revision)
	}
	item, err := scanPost(row, now)
	var driverError *sqlite.Error
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return post{}, errPostChanged
	case errors.As(err, &driverError) && driverError.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE:
		var inTrash bool
		if err := tx.QueryRowContext(ctx, "SELECT trashed_at IS NOT NULL FROM posts WHERE slug = ?", input.Slug).Scan(&inTrash); err != nil {
			return post{}, err
		}
		if inTrash {
			return post{}, trashedSlug(input.Slug)
		}
		return post{}, errSlugTaken
	case err != nil:
		return post{}, fmt.Errorf("save post: %w", err)
	}
	if err := a.updateAttachments(ctx, tx, item.ID, files, remove); err != nil {
		return post{}, err
	}
	if err := a.updateInlineImages(ctx, tx, item, images, input.fromEditor); err != nil {
		return post{}, err
	}
	if scheduledUntil != nil && !scheduledUntil.After(a.now()) {
		return post{}, errWentLive
	}
	item.Markdown = input.Markdown
	return a.commitPost(tx, item, input.Publication)
}

func (a *app) commitPost(tx *sql.Tx, item post, action string) (post, error) {
	if action == "schedule" && !item.PublishAt.After(a.now()) {
		return post{}, validationError("定时时间已过，请重新选择未来的发布时间")
	}
	if err := tx.Commit(); err != nil {
		return post{}, err
	}
	return item, nil
}
