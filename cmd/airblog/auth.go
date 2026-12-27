package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	sessionCookie = "airblog_session"
	sessionLife   = 24 * time.Hour
)

type loginLimiter struct {
	sync.Mutex
	window   int64
	attempts map[string]int
}

func (l *loginLimiter) allow(ip string, now time.Time) bool {
	l.Lock()
	defer l.Unlock()
	if minute := now.Unix() / 60; l.attempts == nil || minute != l.window {
		l.attempts = make(map[string]int)
		l.window = minute
	}
	count, known := l.attempts[ip]
	if count >= 8 || (!known && len(l.attempts) >= 4096) {
		return false
	}
	l.attempts[ip]++
	return true
}

func tokenDigest(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func (a *app) sessionDigest(token string) []byte {
	// A password change invalidates sessions created with the previous password.
	return tokenDigest(string(a.adminPassword[:]) + token)
}

func (a *app) setSessionCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/admin/", MaxAge: maxAge,
		HttpOnly: true, Secure: a.config.secureCookies, SameSite: http.SameSiteStrictMode,
	})
}

// Only reopen known admin screens after sign-in. Do not carry search terms,
// visitor IPs, download links or form submissions through the login page.
func loginTarget(path string) string {
	switch path {
	case "/admin/agents", "/admin/traffic", "/admin/posts/new":
		return path
	}
	if raw, ok := strings.CutPrefix(path, "/admin/posts/"); ok {
		id, suffix, nested := strings.Cut(raw, "/")
		if _, valid := positiveID(id); !valid {
			return "/admin/"
		}
		if !nested || suffix == "history" {
			return path
		}
		version, history := strings.CutPrefix(suffix, "history/")
		if _, valid := positiveID(version); history && valid {
			return path
		}
	}
	return "/admin/"
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	password := sha256.Sum256([]byte(r.PostFormValue("password")))
	target := loginTarget(r.PostFormValue("next"))
	retry := func(code int, message string) {
		a.render(w, code, "login", view{Title: "登录", LoginNext: target, Error: message})
	}
	now := a.now()
	if !a.loginAttempts.allow(a.clientIP(r), now) {
		retry(http.StatusTooManyRequests, "登录尝试过多，请稍后再试。")
		return
	}
	keys := a.turnstile.active
	if keys != nil {
		if err := a.turnstile.verify(r.Context(), keys, r.PostFormValue("cf-turnstile-response"), loginAction); err != nil {
			retry(verificationStatus(err), err.Error())
			return
		}
	}
	if subtle.ConstantTimeCompare(password[:], a.adminPassword[:]) != 1 {
		retry(http.StatusUnauthorized, "密码有误，请重试。")
		return
	}
	token := rand.Text()
	_, err := a.db.ExecContext(r.Context(), "INSERT INTO sessions (digest, expires) VALUES (?, ?)",
		a.sessionDigest(token), now.Add(sessionLife).Unix())
	if err != nil {
		a.internalError(w, err)
		return
	}
	a.setSessionCookie(w, token, int(sessionLife.Seconds()))
	if keys != nil {
		a.allowVisit(w, keys)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	cookie, _ := r.Cookie(sessionCookie)
	if _, err := a.db.ExecContext(r.Context(), "DELETE FROM sessions WHERE digest = ?", a.sessionDigest(cookie.Value)); err != nil {
		a.internalError(w, err)
		return
	}
	a.setSessionCookie(w, "", -1)
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

func (a *app) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie(sessionCookie); err == nil {
			var valid int
			err := a.db.QueryRowContext(r.Context(), "SELECT 1 FROM sessions WHERE digest = ? AND expires > ?",
				a.sessionDigest(cookie.Value), a.now().Unix()).Scan(&valid)
			if err == nil {
				next(w, r)
				return
			}
			if !errors.Is(err, sql.ErrNoRows) {
				a.internalError(w, err)
				return
			}
		}
		loginURL := "/admin/login"
		if target := loginTarget(r.URL.Path); r.Method == http.MethodGet && target != "/admin/" {
			loginURL += "?next=" + url.QueryEscape(target)
		} else if r.Pattern == "POST /admin/agents/{id}/revoke" {
			// After an expired session, return to the list for a fresh decision.
			loginURL += "?next=" + url.QueryEscape("/admin/agents")
		}
		http.Redirect(w, r, loginURL, http.StatusSeeOther)
	}
}

var agentPermissions = []string{"read", "draft", "write"}

type agent struct {
	ID         int64
	Name       string
	Permission string
	CreatedAt  time.Time
	RevokedAt  *time.Time
}

func (a *app) listAgents(ctx context.Context) ([]agent, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id, name, permission, created_at, revoked_at
		FROM agents ORDER BY revoked_at IS NOT NULL, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var agents []agent
	for rows.Next() {
		var item agent
		var created int64
		var revoked sql.NullInt64
		if err := rows.Scan(&item.ID, &item.Name, &item.Permission, &created, &revoked); err != nil {
			return nil, err
		}
		item.CreatedAt = time.Unix(created, 0).UTC()
		if revoked.Valid {
			at := time.Unix(revoked.Int64, 0).UTC()
			item.RevokedAt = &at
		}
		agents = append(agents, item)
	}
	return agents, rows.Err()
}

// The plaintext secret exists only in the issuance response, never in agent
// list entries. Use the inserted row's ID even when names are identical.
type agentReceipt struct {
	ID                      int64
	Name, Permission, Token string
}

func (a *app) createAgent(ctx context.Context, name, permission string) (agentReceipt, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 80 {
		return agentReceipt{}, validationError("Agent 名称需要 1–80 个字符")
	}
	if !slices.Contains(agentPermissions, permission) {
		return agentReceipt{}, validationError("请选择 Agent 权限")
	}
	receipt := agentReceipt{Name: name, Permission: permission, Token: "ab_" + rand.Text()}
	err := a.db.QueryRowContext(ctx, "INSERT INTO agents (name, permission, digest, created_at) VALUES (?, ?, ?, ?) RETURNING id",
		name, permission, tokenDigest(receipt.Token), a.now().Unix()).Scan(&receipt.ID)
	if err != nil {
		return agentReceipt{}, err
	}
	return receipt, nil
}
