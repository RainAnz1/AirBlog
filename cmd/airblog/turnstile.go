package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	siteVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	visitCookie   = "airblog_visit"
	visitLifetime = 24 * time.Hour
	visitAction   = "airblog_visit"
	loginAction   = "airblog_login"
)

type turnstileKeys struct {
	SiteKey, SecretKey, Hostname, SigningKey string
}

// Configuration is read once at startup. HTTP handlers never change it.
type turnstile struct {
	active *turnstileKeys
	client http.Client
}

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{10,128}$`)

func (ts *turnstile) load(path string) error {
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

var errVerification = errors.New("人机验证未通过或已过期，请重新验证。")
var errProvider = errors.New("暂时无法连接人机验证服务，请稍后重试。")

// Always verify the token for the intended operation on the configured host.
// Neither a visit token nor an admin setup token can be used to log in.
func (ts *turnstile) verify(ctx context.Context, keys *turnstileKeys, token, action string) error {
	if token == "" || len(token) > 2048 {
		return errVerification
	}
	data := url.Values{"secret": {keys.SecretKey}, "response": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, siteVerifyURL, strings.NewReader(data.Encode()))
	if err != nil {
		return errProvider
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := ts.client.Do(req)
	if err != nil {
		return errProvider
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errProvider
	}
	var result struct {
		Success  bool   `json:"success"`
		Hostname string `json:"hostname"`
		Action   string `json:"action"`
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 16385))
	if err != nil || len(body) > 16384 || json.Unmarshal(body, &result) != nil {
		return errProvider
	}
	if !result.Success || !strings.EqualFold(result.Hostname, keys.Hostname) || result.Action != action {
		return errVerification
	}
	return nil
}

func (keys *turnstileKeys) sign(value string) string {
	mac := hmac.New(sha256.New, []byte(keys.SigningKey))
	mac.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (a *app) allowVisit(w http.ResponseWriter, keys *turnstileKeys) {
	exp := a.now().Add(visitLifetime)
	value := strconv.FormatInt(exp.Unix(), 10) + "." + rand.Text()
	http.SetCookie(w, &http.Cookie{
		Name: visitCookie, Value: value + "." + keys.sign(value), Path: "/",
		Expires: exp, MaxAge: int(visitLifetime.Seconds()), Secure: a.config.secureCookies,
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

func (a *app) hasVisit(r *http.Request, keys *turnstileKeys) bool {
	cookie, err := r.Cookie(visitCookie)
	if err != nil || len(cookie.Value) > 128 {
		return false
	}
	fields := strings.Split(cookie.Value, ".")
	if len(fields) != 3 {
		return false
	}
	exp, err := strconv.ParseInt(fields[0], 10, 64)
	return err == nil && exp > a.now().Unix() &&
		hmac.Equal([]byte(fields[2]), []byte(keys.sign(fields[0]+"."+fields[1])))
}

func (a *app) requireVisit(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if keys := a.turnstile.active; keys != nil {
			w.Header().Set("Cache-Control", "private, no-store")
			if !a.hasVisit(r, keys) {
				a.render(w, http.StatusOK, "challenge", view{
					Title: "访问验证", Section: "challenge", SiteKey: keys.SiteKey, Action: visitAction,
				})
				return
			}
		}
		next(w, r)
	}
}

func verificationStatus(err error) int {
	if errors.Is(err, errProvider) {
		return http.StatusServiceUnavailable
	}
	return http.StatusForbidden
}

func (a *app) verifyVisit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	keys := a.turnstile.active
	if keys == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodPost {
		if err := a.turnstile.verify(r.Context(), keys, r.PostFormValue("cf-turnstile-response"), visitAction); err != nil {
			http.Error(w, err.Error(), verificationStatus(err))
			return
		}
		a.allowVisit(w, keys)
	} else if !a.hasVisit(r, keys) {
		// Confirm that the browser accepted the cookie before reloading the original URL.
		http.Error(w, "请允许本站使用 Cookie，然后重试。", http.StatusForbidden)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
