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
	Slug        string `json:"slug,omitempty"`
	Markdown    string `json:"markdown"`
	Publication string `json:"publication,omitempty" jsonschema:"keep, draft, publish, or schedule. Defaults to keep."`
	Schedule    string `json:"schedule,omitempty" jsonschema:"Scheduled time in RFC 3339 with an explicit offset."`
}

var (
	slugPattern    = regexp.MustCompile(`^[\p{L}\p{N}]+(-[\p{L}\p{N}]+)*$`)
	errPostChanged = errors.New("文章已经被其他操作更新，请重新打开后再保存")
	errSlugTaken   = errors.New("这个链接别名已被使用，请换一个")
)

type validationError string

func (e validationError) Error() string { return string(e) }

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

func preparePost(input postInput, now time.Time) (postInput, *int64, error) {
	input.Title = strings.TrimSpace(input.Title)
	input.Slug = strings.ToLower(strings.TrimSpace(input.Slug))
	if input.Slug == "" {
		input.Slug = makeSlug(input.Title)
	}
	switch {
	case input.Title == "" || !utf8.ValidString(input.Title) || utf8.RuneCountInString(input.Title) > 150:
		return input, nil, validationError("标题需要 1–150 个字符")
	case !slugPattern.MatchString(input.Slug) || utf8.RuneCountInString(input.Slug) > 100:
		return input, nil, validationError("链接别名需要 1–100 个字符，使用文字、数字或连字符")
	case len(input.Markdown) > maxMarkdown || !utf8.ValidString(input.Markdown):
		return input, nil, validationError("正文必须是 UTF-8，且不超过 512 KiB")
	case input.ID < 0 || (input.ID > 0 && input.Revision < 1):
		return input, nil, validationError("编辑现有文章时需要提供当前版本")
	}
	if input.Publication == "" {
		input.Publication = "keep"
	}
	publishAt, err := publicationTime(input.Publication, input.Schedule, now)
	return input, publishAt, err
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

const postColumns = "id, title, slug, markdown, publish_at, updated_at, revision"

func (a *app) getPost(ctx context.Context, id int64) (post, error) {
	return scanPost(a.db.QueryRowContext(ctx, "SELECT "+postColumns+" FROM posts WHERE id = ?", id), a.now())
}

func (a *app) publicPost(ctx context.Context, slug string) (post, error) {
	now := a.now()
	return scanPost(a.db.QueryRowContext(ctx,
		"SELECT "+postColumns+" FROM posts WHERE slug = ? AND publish_at <= ?", slug, now.Unix()), now)
}

type postFilter struct {
	Public        bool
	Query, Status string
}

func (a *app) listPosts(ctx context.Context, page int, filter postFilter) ([]post, bool, error) {
	now := a.now()
	// Limit the amount of Markdown read for extracts. Admin and MCP listings need none.
	body, order := "''", "updated_at"
	if filter.Public {
		body, order = "substr(markdown, 1, 1500)", "publish_at"
		filter.Status = "published"
	}
	query := "SELECT id, title, slug, " + body + ", publish_at, updated_at, revision FROM posts WHERE 1=1"
	var args []any
	switch filter.Status {
	case "published":
		query += " AND publish_at <= ?"
		args = append(args, now.Unix())
	case "scheduled":
		query += " AND publish_at > ?"
		args = append(args, now.Unix())
	case "draft":
		query += " AND publish_at IS NULL"
	}
	if filter.Query != "" {
		query += " AND instr(lower(title), lower(?)) > 0"
		args = append(args, filter.Query)
	}
	query += " ORDER BY " + order + " DESC, id DESC LIMIT ? OFFSET ?"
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
	now := a.now()
	input, published, err := preparePost(input, now)
	if err != nil {
		return post{}, err
	}
	// A failed edit or revision conflict must leave downloads exactly as they were.
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return post{}, err
	}
	defer tx.Rollback()
	var row *sql.Row
	if input.ID == 0 {
		row = tx.QueryRowContext(ctx, `INSERT INTO posts (title, slug, markdown, publish_at, updated_at)
			VALUES (?, ?, ?, ?, ?) RETURNING `+postColumns, input.Title, input.Slug, input.Markdown, published, now.Unix())
	} else {
		row = tx.QueryRowContext(ctx, `UPDATE posts SET title = ?, slug = ?, markdown = ?,
			publish_at = CASE WHEN ? = 'keep' THEN publish_at WHEN ? = 'publish' AND publish_at <= ? THEN publish_at ELSE ? END,
			updated_at = ?, revision = revision + 1 WHERE id = ? AND revision = ? RETURNING `+postColumns,
			input.Title, input.Slug, input.Markdown, input.Publication, input.Publication, now.Unix(), published, now.Unix(), input.ID, input.Revision)
	}
	item, err := scanPost(row, now)
	var driverError *sqlite.Error
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return post{}, errPostChanged
	case errors.As(err, &driverError) && driverError.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE:
		return post{}, errSlugTaken
	case err != nil:
		return post{}, fmt.Errorf("save post: %w", err)
	}
	if err := a.updateAttachments(ctx, tx, item.ID, add, remove); err != nil {
		return post{}, err
	}
	if err := tx.Commit(); err != nil {
		return post{}, err
	}
	return item, nil
}
