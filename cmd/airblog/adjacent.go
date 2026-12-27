package main

import "context"

// Seek in both directions from the article's position in the public feed.
// One statement keeps the two links in the same SQLite snapshot.
func (a *app) adjacentPosts(ctx context.Context, item post) (newer, older *post, err error) {
	now := a.now().Unix()
	if item.PublishAt == nil || item.PublishAt.Unix() > now {
		return nil, nil, nil
	}
	// The older range ends at an already-public timestamp. Only the
	// newer range needs an additional upper bound for scheduled entries.
	stamp := item.PublishAt.Unix()
	rows, err := a.db.QueryContext(ctx, `
		WITH newer AS (
			SELECT title, slug FROM posts
			WHERE (publish_at, id) > (?, ?) AND publish_at <= ? AND id <> ? AND trashed_at IS NULL
			ORDER BY publish_at ASC, id ASC LIMIT 1
		), older AS (
			SELECT title, slug FROM posts
			WHERE (publish_at, id) < (?, ?) AND id <> ? AND trashed_at IS NULL
			ORDER BY publish_at DESC, id DESC LIMIT 1
		)
		SELECT 1, title, slug FROM newer
		UNION ALL
		SELECT 0, title, slug FROM older`,
		stamp, item.ID, now, item.ID, stamp, item.ID, item.ID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var isNewer bool
		var neighbor post
		if err := rows.Scan(&isNewer, &neighbor.Title, &neighbor.Slug); err != nil {
			return nil, nil, err
		}
		if isNewer {
			newer = &neighbor
		} else {
			older = &neighbor
		}
	}
	return newer, older, rows.Err()
}
