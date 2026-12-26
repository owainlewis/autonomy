package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const cookieName = "autonomy_session"
const sessionTTL = 8 * time.Hour
const authSchema = `
CREATE TABLE IF NOT EXISTS admin(id INTEGER PRIMARY KEY CHECK(id=1),username TEXT NOT NULL, password_hash BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(token_hash TEXT PRIMARY KEY,expires INTEGER NOT NULL);
`

type limiter struct {
	mu       sync.Mutex
	since    time.Time
	attempts int
}

func (l *limiter) allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.since) > 5*time.Minute {
		l.since = time.Now()
		l.attempts = 0
	}
	if l.attempts >= 5 {
		return false
	}
	l.attempts++
	return true
}
func (l *limiter) reset() { l.mu.Lock(); defer l.mu.Unlock(); l.since = time.Now(); l.attempts = 0 }
func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
func (a *App) hasAdmin() (bool, error) {
	var id int
	e := a.db.QueryRow("SELECT id FROM admin WHERE id=1").Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	return e == nil, e
}
func (a *App) setupAdmin(username, password string) error {
	username = strings.TrimSpace(username)
	if len(username) < 3 || len(username) > 64 || strings.ContainsAny(username, "\r\n\x00") || len(password) < 12 || len(password) > 72 {
		return errors.New("username 3–64 characters; password 12–72 bytes required")
	}
	hash, e := bcrypt.GenerateFromPassword([]byte(password), 12)
	if e != nil {
		return errors.New("password could not be secured")
	}
	res, e := a.db.Exec("INSERT OR IGNORE INTO admin(id,username,password_hash) VALUES(1,?,?)", username, hash)
	if e != nil {
		return errors.New("setup unavailable")
	}
	n, e := res.RowsAffected()
	if e != nil || n != 1 {
		return errors.New("administrator already exists")
	}
	return nil
}
func (a *App) validateLogin(username, password string) bool {
	if len(username) > 64 || len(password) > 72 {
		return false
	}
	var u string
	var hash []byte
	if a.db.QueryRow("SELECT username,password_hash FROM admin WHERE id=1").Scan(&u, &hash) != nil {
		return false
	}
	valid := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	return valid && u == strings.TrimSpace(username)
}
func (a *App) issueSession(w http.ResponseWriter) error {
	var raw [32]byte
	if _, e := rand.Read(raw[:]); e != nil {
		return e
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	expiry := time.Now().Add(sessionTTL)
	tx, e := a.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec("DELETE FROM sessions WHERE expires<=?", now()); e != nil {
		return e
	}
	if _, e = tx.Exec("INSERT INTO sessions(token_hash,expires) VALUES(?,?)", tokenHash(token), expiry.Unix()); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds()), Expires: expiry})
	return nil
}
func (a *App) authenticated(r *http.Request) bool {
	c, e := r.Cookie(cookieName)
	if e != nil || len(c.Value) != 43 {
		return false
	}
	var n int
	e = a.db.QueryRow("SELECT COUNT(*) FROM sessions WHERE token_hash=? AND expires>?", tokenHash(c.Value), now()).Scan(&n)
	return e == nil && n == 1
}
func (a *App) logout(w http.ResponseWriter, r *http.Request) error {
	if c, e := r.Cookie(cookieName); e == nil {
		if _, e = a.db.Exec("DELETE FROM sessions WHERE token_hash=?", tokenHash(c.Value)); e != nil {
			return e
		}
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	return nil
}
func loopbackClient(r *http.Request) bool {
	h, _, e := net.SplitHostPort(r.RemoteAddr)
	return e == nil && net.ParseIP(h) != nil && net.ParseIP(h).IsLoopback()
}
func (a *App) authRoute(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/auth/") {
		return false
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/auth/status":
		exists, e := a.hasAdmin()
		if e != nil {
			send(w, 500, map[string]string{"error": "authentication unavailable"})
			return true
		}
		send(w, 200, map[string]bool{"setup": !exists, "authenticated": a.authenticated(r)})
	case r.Method == "POST" && (r.URL.Path == "/api/auth/setup" || r.URL.Path == "/api/auth/login"):
		if !loopbackClient(r) {
			send(w, 403, map[string]string{"error": "local authentication required"})
			return true
		}
		if !a.authLimiter.allow() {
			send(w, 429, map[string]string{"error": "Too many attempts. Try again in five minutes."})
			return true
		}
		var in struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if e := decode(w, r, &in); e != nil {
			send(w, 400, map[string]string{"error": "Invalid credentials format"})
			return true
		}
		if r.URL.Path == "/api/auth/setup" {
			if e := a.setupAdmin(in.Username, in.Password); e != nil {
				send(w, 400, map[string]string{"error": e.Error()})
				return true
			}
		} else if !a.validateLogin(in.Username, in.Password) {
			send(w, 401, map[string]string{"error": "Invalid username or password"})
			return true
		}
		if e := a.issueSession(w); e != nil {
			send(w, 500, map[string]string{"error": "session unavailable"})
			return true
		}
		a.authLimiter.reset()
		send(w, 200, map[string]bool{"authenticated": true})
	case r.Method == "POST" && r.URL.Path == "/api/auth/logout":
		if e := a.logout(w, r); e != nil {
			send(w, 500, map[string]string{"error": "logout failed"})
			return true
		}
		send(w, 200, map[string]bool{"authenticated": false})
	default:
		send(w, 404, map[string]string{"error": "not found"})
	}
	return true
}
