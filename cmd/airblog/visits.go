package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const visitRetention = 30 * 24 * time.Hour

type counts struct {
	Views    int `json:"views"`
	Visitors int `json:"visitors"`
}

type pageCounts struct {
	Path string `json:"path"`
	counts
}

type siteStats struct {
	Total counts       `json:"total"`
	Pages []pageCounts `json:"top_pages"`
}

type visit struct {
	Path, IP string
	At       time.Time
}

func (a *app) trusted(address netip.Addr) bool {
	for _, prefix := range a.config.trustedProxies {
		if prefix.Contains(address.Unmap()) {
			return true
		}
	}
	return false
}

func (a *app) clientIP(r *http.Request) string {
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	address := remote.Addr().Unmap().WithZone("")
	if !a.trusted(address) {
		return address.String()
	}
	chain := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for index := len(chain) - 1; index >= 0; index-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(chain[index]))
		if err != nil || hop.Zone() != "" {
			break
		}
		address = hop.Unmap()
		if !a.trusted(address) {
			break
		}
	}
	return address.String()
}

func (a *app) recordView(r *http.Request, path string) {
	ip := a.clientIP(r)
	if r.Method != http.MethodGet || ip == "" {
		return
	}
	if _, err := a.db.ExecContext(r.Context(), "INSERT INTO visits (path, ip, visited_at) VALUES (?, ?, ?)",
		path, ip, a.now().Unix()); err != nil {
		slog.Warn("record page visit", "error", err)
	}
}

func (a *app) visitStats(ctx context.Context) (siteStats, error) {
	stats, _, err := a.queryVisits(ctx, "", "", false)
	return stats, err
}

func (a *app) trafficReport(ctx context.Context, ip, path string) (siteStats, []visit, error) {
	return a.queryVisits(ctx, ip, path, true)
}

func (a *app) queryVisits(ctx context.Context, ip, path string, includeDetails bool) (siteStats, []visit, error) {
	stats := siteStats{Pages: make([]pageCounts, 0)}
	// Use the same snapshot and time window for totals, rankings and details.
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return stats, nil, err
	}
	defer tx.Rollback()
	now := a.now()
	from := " FROM visits WHERE visited_at BETWEEN ? AND ?"
	args := []any{now.Add(-visitRetention).Unix(), now.Unix()}
	if ip != "" {
		from += " AND ip = ?"
		args = append(args, ip)
	}
	if path != "" {
		from += " AND path = ?"
		args = append(args, path)
	}
	err = tx.QueryRowContext(ctx, "SELECT COUNT(*), COUNT(DISTINCT ip)"+from, args...).
		Scan(&stats.Total.Views, &stats.Total.Visitors)
	if err != nil || stats.Total.Views == 0 {
		return stats, nil, err
	}
	if path == "" {
		stats.Pages, err = topPages(ctx, tx, from, args)
		if err != nil {
			return stats, nil, err
		}
	}
	if !includeDetails {
		return stats, nil, nil
	}

	rows, err := tx.QueryContext(ctx, "SELECT path, ip, visited_at"+from+" ORDER BY visited_at DESC, id DESC LIMIT 100", args...)
	if err != nil {
		return stats, nil, err
	}
	defer rows.Close()
	var visits []visit
	for rows.Next() {
		var item visit
		var at int64
		if err := rows.Scan(&item.Path, &item.IP, &at); err != nil {
			return stats, nil, err
		}
		item.At = time.Unix(at, 0)
		visits = append(visits, item)
	}
	return stats, visits, rows.Err()
}

func topPages(ctx context.Context, tx *sql.Tx, from string, args []any) ([]pageCounts, error) {
	rows, err := tx.QueryContext(ctx, "SELECT path, COUNT(*), COUNT(DISTINCT ip)"+from+
		" GROUP BY path ORDER BY COUNT(*) DESC, path LIMIT 20", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pages []pageCounts
	for rows.Next() {
		var item pageCounts
		if err := rows.Scan(&item.Path, &item.Views, &item.Visitors); err != nil {
			return nil, err
		}
		pages = append(pages, item)
	}
	return pages, rows.Err()
}

func (a *app) cleanRecords(ctx context.Context) {
	if err := a.cleanAttachments(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("expire attachments", "error", err)
	}
	now := a.now()
	if _, err := a.db.ExecContext(ctx, "DELETE FROM visits WHERE visited_at < ?", now.Add(-visitRetention).Unix()); err != nil && ctx.Err() == nil {
		slog.Warn("expire visits", "error", err)
	}
	if _, err := a.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires <= ?", now.Unix()); err != nil && ctx.Err() == nil {
		slog.Warn("expire sessions", "error", err)
	}
}
