package main

import (
	"context"
	"database/sql"
	"time"
)

func (a *app) postHistory(ctx context.Context, id int64) (post, []post, error) {
	// Fetch the current title and past versions in one snapshot. Leave large
	// Markdown bodies out of the list, including for posts without prior edits.
	rows, err := a.db.QueryContext(ctx, `SELECT p.title, p.revision, h.revision, h.title, h.slug, h.updated_at
		FROM posts p LEFT JOIN post_history h ON h.post_id = p.id
		WHERE p.id = ? AND p.trashed_at IS NULL ORDER BY h.revision DESC`, id)
	if err != nil {
		return post{}, nil, err
	}
	defer rows.Close()
	current := post{ID: id}
	var items []post
	for rows.Next() {
		var revision, updated sql.NullInt64
		var title, slug sql.NullString
		if err := rows.Scan(&current.Title, &current.Revision, &revision, &title, &slug, &updated); err != nil {
			return post{}, nil, err
		}
		if !revision.Valid {
			continue
		}
		items = append(items, post{ID: id, Revision: revision.Int64, Title: title.String,
			Slug: slug.String, UpdatedAt: time.Unix(updated.Int64, 0).UTC()})
	}
	if err := rows.Err(); err != nil {
		return post{}, nil, err
	}
	if current.Revision == 0 {
		return post{}, nil, sql.ErrNoRows
	}
	return current, items, nil
}

func (a *app) postVersion(ctx context.Context, id, revision int64) (post, error) {
	var item post
	var updated int64
	err := a.db.QueryRowContext(ctx, `SELECT h.post_id, h.revision, h.title, h.slug, h.updated_at, h.markdown
		FROM post_history h JOIN posts p ON p.id = h.post_id
		WHERE h.post_id = ? AND h.revision = ? AND p.trashed_at IS NULL`, id, revision).
		Scan(&item.ID, &item.Revision, &item.Title, &item.Slug, &updated, &item.Markdown)
	if err != nil {
		return post{}, err
	}
	item.UpdatedAt = time.Unix(updated, 0).UTC()
	return item, nil
}
