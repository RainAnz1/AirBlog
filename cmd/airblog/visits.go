package main

import (
	"context"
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
	stats := siteStats{Pages: make([]pageCounts, 0)}
	cutoff := a.now().Add(-visitRetention).Unix()
	err := a.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT ip) FROM visits WHERE visited_at >= ?`, cutoff).
		Scan(&stats.Total.Views, &stats.Total.Visitors)
	if err != nil {
		return stats, err
	}
	rows, err := a.db.QueryContext(ctx, `SELECT path, COUNT(*), COUNT(DISTINCT ip) FROM visits WHERE visited_at >= ?
		GROUP BY path ORDER BY COUNT(*) DESC, path LIMIT 20`, cutoff)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	for rows.Next() {
		var item pageCounts
		if err := rows.Scan(&item.Path, &item.Views, &item.Visitors); err != nil {
			return stats, err
		}
		stats.Pages = append(stats.Pages, item)
	}
	return stats, rows.Err()
}

func (a *app) recentVisits(ctx context.Context, ip, path string) ([]visit, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT path, ip, visited_at FROM visits WHERE visited_at >= ?
		AND (? = '' OR ip = ?) AND (? = '' OR path = ?) ORDER BY visited_at DESC, id DESC LIMIT 100`,
		a.now().Add(-visitRetention).Unix(), ip, ip, path, path)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var visits []visit
	for rows.Next() {
		var item visit
		var at int64
		if err := rows.Scan(&item.Path, &item.IP, &at); err != nil {
			return nil, err
		}
		item.At = time.Unix(at, 0)
		visits = append(visits, item)
	}
	return visits, rows.Err()
}

func (a *app) cleanRecords(ctx context.Context) {
	if err := a.cleanAttachments(ctx); err != nil {
		slog.Warn("expire attachments", "error", err)
	}
	now := a.now()
	if _, err := a.db.ExecContext(ctx, "DELETE FROM visits WHERE visited_at < ?", now.Add(-visitRetention).Unix()); err != nil {
		slog.Warn("expire visits", "error", err)
	}
	if _, err := a.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires <= ?", now.Unix()); err != nil {
		slog.Warn("expire sessions", "error", err)
	}
}
