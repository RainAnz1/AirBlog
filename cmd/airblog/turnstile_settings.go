package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{10,128}$`)

func (ts *turnstile) load(path string) error {
	ts.file = path
	ts.client = http.Client{
		Timeout:       7 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var keys turnstileKeys
	if json.Unmarshal(data, &keys) != nil || !keyPattern.MatchString(keys.SiteKey) ||
		!keyPattern.MatchString(keys.SecretKey) || keys.Hostname == "" || len(keys.SigningKey) < 32 {
		return errors.New("invalid Turnstile configuration")
	}
	ts.active = &keys
	return nil
}

// Publish the entire key pair atomically. The file is outside the static asset tree.
func (ts *turnstile) save(keys *turnstileKeys) error {
	f, err := os.CreateTemp(filepath.Dir(ts.file), ".airblog-turnstile-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(keys)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), ts.file)
}

func widgetHost(r *http.Request) string {
	return strings.ToLower((&url.URL{Host: r.Host}).Hostname())
}

func (a *app) securityView(w http.ResponseWriter, r *http.Request, code int, data view) {
	data.Section, data.Title = "security", "人机验证"
	data.VerificationHost = widgetHost(r)
	data.VerificationEnabled = a.turnstile.current() != nil
	a.render(w, code, "security", data)
}

func (a *app) securityPage(w http.ResponseWriter, r *http.Request) {
	a.securityView(w, r, http.StatusOK, view{})
}

func (a *app) prepareTurnstile(w http.ResponseWriter, r *http.Request) {
	site := strings.TrimSpace(r.PostFormValue("site_key"))
	secret := strings.TrimSpace(r.PostFormValue("secret_key"))
	if !keyPattern.MatchString(site) || !keyPattern.MatchString(secret) || site == secret {
		a.securityView(w, r, http.StatusUnprocessableEntity, view{Error: "请检查站点密钥和服务端密钥是否填写正确。"})
		return
	}
	// This page accepts secrets without any third-party scripts. The next page
	// receives only the public site key and an opaque, session-bound attempt ID.
	cookie, _ := r.Cookie(sessionCookie)
	attempt := &setupAttempt{
		keys: turnstileKeys{SiteKey: site, SecretKey: secret, Hostname: widgetHost(r), SigningKey: rand.Text() + rand.Text()},
		id:   rand.Text(), session: string(a.sessionDigest(cookie.Value)), expires: a.now().Add(10 * time.Minute),
	}
	ts := &a.turnstile
	ts.mu.Lock()
	ts.pending = attempt
	ts.mu.Unlock()
	a.securityView(w, r, http.StatusOK, view{SetupID: attempt.id, SiteKey: site, Action: setupAction})
}

func (a *app) enableTurnstile(w http.ResponseWriter, r *http.Request) {
	ts := &a.turnstile
	ts.mu.RLock()
	pending := ts.pending
	ts.mu.RUnlock()
	cookie, _ := r.Cookie(sessionCookie)
	if pending == nil || pending.id != r.PostFormValue("setup_id") || pending.session != string(a.sessionDigest(cookie.Value)) ||
		pending.keys.Hostname != widgetHost(r) || !a.now().Before(pending.expires) {
		a.securityView(w, r, http.StatusConflict, view{Error: "配置已过期，请重新填写。"})
		return
	}
	if err := ts.verify(r.Context(), &pending.keys, r.PostFormValue("cf-turnstile-response"), setupAction); err != nil {
		a.securityView(w, r, verificationStatus(err), view{Error: "未能确认密钥和域名，原配置未变。" + err.Error(),
			SetupID: pending.id, SiteKey: pending.keys.SiteKey, Action: setupAction})
		return
	}
	ts.mu.Lock()
	if ts.pending != pending || !a.now().Before(pending.expires) {
		ts.mu.Unlock()
		a.securityView(w, r, http.StatusConflict, view{Error: "配置已更新，请重试。"})
		return
	}
	err := ts.save(&pending.keys)
	if err == nil {
		ts.active, ts.pending = &pending.keys, nil
	}
	ts.mu.Unlock()
	if err != nil {
		a.internalError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/security", http.StatusSeeOther)
}

func (a *app) disableTurnstile(w http.ResponseWriter, r *http.Request) {
	ts := &a.turnstile
	ts.mu.Lock()
	err := os.Remove(ts.file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		ts.mu.Unlock()
		a.internalError(w, err)
		return
	}
	ts.active, ts.pending = nil, nil
	ts.mu.Unlock()
	http.Redirect(w, r, "/admin/security", http.StatusSeeOther)
}
