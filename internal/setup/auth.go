package setup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const cookieName = "processor_setup_session"

type acceptedKey struct{}

// Accepted is an in-process authorization proof; a wire header cannot manufacture it.
func Accepted(r *http.Request) bool { ok, _ := r.Context().Value(acceptedKey{}).(bool); return ok }

type LocalAuth struct {
	scheme  string
	origins map[string]bool
	hosts   map[string]bool
	cookie  string
	token   [32]byte
}

func NewLocalAuth(origin, token string) (*LocalAuth, error) {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || u.Scheme != "http" && u.Scheme != "https" || token == "" {
		return nil, ErrState
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return nil, ErrState
	}
	a := &LocalAuth{scheme: u.Scheme, origins: map[string]bool{}, hosts: map[string]bool{}, cookie: rand.Text() + rand.Text(), token: sha256.Sum256([]byte(token))}
	for _, name := range []string{"localhost", "127.0.0.1", "::1"} {
		h := name
		if u.Port() != "" {
			h = net.JoinHostPort(name, u.Port())
		} else if name == "::1" {
			h = "[::1]"
		}
		a.hosts[h] = true
		a.origins[u.Scheme+"://"+h] = true
	}
	return a, nil
}
func (a *LocalAuth) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		sameOrigin := origin == a.scheme+"://"+r.Host
		site := r.Header.Get("Sec-Fetch-Site")
		if !a.hosts[r.Host] || origin != "" && (!a.origins[origin] || !sameOrigin) || site != "" && site != "same-origin" && site != "none" {
			http.Error(w, "setup origin refused", http.StatusForbidden)
			return
		}
		// An explicitly supplied credential never falls back to the browser session.
		bearer := false
		if _, present := r.Header["Authorization"]; present {
			sum := sha256.Sum256([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
			bearer = strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") && subtle.ConstantTimeCompare(sum[:], a.token[:]) == 1
			if !bearer {
				http.Error(w, "workflow credential required", http.StatusUnauthorized)
				return
			}
		}
		cookie := false
		if c, e := r.Cookie(cookieName); e == nil {
			cookie = subtle.ConstantTimeCompare([]byte(c.Value), []byte(a.cookie)) == 1
		}
		unsafe := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
		if unsafe && !bearer && (!cookie || !sameOrigin || !a.origins[origin]) {
			http.Error(w, "workflow credential required", http.StatusUnauthorized)
			return
		}
		if r.Method == "GET" && (r.URL.Path == "/ui/" || r.URL.Path == "/ui/session") {
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: a.cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: a.scheme == "https"})
			if r.URL.Path == "/ui/session" {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				json.NewEncoder(w).Encode(map[string]string{"mode": "cookie"})
				return
			}
		}
		if bearer || cookie {
			r = r.WithContext(context.WithValue(r.Context(), acceptedKey{}, true))
		}
		next.ServeHTTP(w, r)
	})
}
