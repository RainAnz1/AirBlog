package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"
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

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	password := sha256.Sum256([]byte(r.PostFormValue("password")))
	now := a.now()
	if !a.loginAttempts.allow(a.clientIP(r), now) {
		a.render(w, http.StatusTooManyRequests, "login", view{Error: "登录尝试过多，请稍后再试。"})
		return
	}
	keys := a.turnstile.current()
	if keys != nil {
		if err := a.turnstile.verify(r.Context(), keys, r.PostFormValue("cf-turnstile-response"), loginAction); err != nil {
			a.render(w, verificationStatus(err), "login", view{Title: "登录", Error: err.Error()})
			return
		}
	}
	if subtle.ConstantTimeCompare(password[:], a.adminPassword[:]) != 1 {
		a.render(w, http.StatusUnauthorized, "login", view{Error: "密码有误，请重试。"})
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
	http.Redirect(w, r, "/admin/", http.StatusSeeOther)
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
		http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
	}
}

type agent struct {
	ID         int64
	Name       string
	Permission string
	Revoked    bool
}

func (a *app) listAgents(ctx context.Context) ([]agent, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id, name, permission, revoked_at IS NOT NULL
		FROM agents ORDER BY revoked_at IS NOT NULL, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var agents []agent
	for rows.Next() {
		var item agent
		if err := rows.Scan(&item.ID, &item.Name, &item.Permission, &item.Revoked); err != nil {
			return nil, err
		}
		agents = append(agents, item)
	}
	return agents, rows.Err()
}

func (a *app) createAgent(ctx context.Context, name, permission string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 80 {
		return "", validationError("Agent 名称需要 1–80 个字符")
	}
	if permission != "read" && permission != "write" {
		return "", validationError("请选择 Agent 权限")
	}
	token := "ab_" + rand.Text()
	_, err := a.db.ExecContext(ctx, "INSERT INTO agents (name, permission, digest, created_at) VALUES (?, ?, ?, ?)",
		name, permission, tokenDigest(token), a.now().Unix())
	return token, err
}
