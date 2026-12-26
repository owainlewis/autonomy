package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func authRequest(t *testing.T, a *App, method, path string, data any, cookie *http.Cookie, origin bool) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(data)
	r := httptest.NewRequest(method, "http://127.0.0.1:8796"+path, bytes.NewReader(b))
	r.RemoteAddr = "127.0.0.1:12345"
	if origin {
		r.Header.Set("Origin", "http://127.0.0.1:8796")
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	return w
}
func TestAuthenticationLifecycle(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	if w := authRequest(t, a, "GET", "/api/state", nil, nil, false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := authRequest(t, a, "GET", "/", nil, nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), "Sign in") {
		t.Fatal(w.Code)
	}
	if w := authRequest(t, a, "GET", "/api/auth/status", nil, nil, false); w.Code != 200 || !strings.Contains(w.Body.String(), "\"setup\":true") {
		t.Fatal(w.Body.String())
	}
	l := addLoop(t, a, "success", "manual", false, false)
	if w := authRequest(t, a, "POST", "/api/loops/"+l+"/run", map[string]bool{"dry": false}, nil, true); w.Code != 401 {
		t.Fatal(w.Code)
	}
	creds := map[string]string{"username": "test-admin", "password": "synthetic-demo-password"}
	if w := authRequest(t, a, "POST", "/api/auth/setup", creds, nil, false); w.Code != 403 {
		t.Fatal(w.Code)
	}
	w := authRequest(t, a, "POST", "/api/auth/setup", creds, nil, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge <= 0 {
		t.Fatal("cookie protection missing")
	}
	var hash []byte
	var token string
	a.db.QueryRow("SELECT password_hash FROM admin").Scan(&hash)
	a.db.QueryRow("SELECT token_hash FROM sessions").Scan(&token)
	if strings.Contains(string(hash), creds["password"]) || token == c.Value {
		t.Fatal("plaintext stored")
	}
	if w := authRequest(t, a, "GET", "/api/state", nil, c, false); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := authRequest(t, a, "POST", "/api/auth/setup", creds, nil, true); w.Code != 400 {
		t.Fatal("setup reused", w.Code)
	}
	if w := authRequest(t, a, "POST", "/api/auth/logout", nil, c, true); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := authRequest(t, a, "GET", "/api/state", nil, c, false); w.Code != 401 {
		t.Fatal("logout cookie retained", w.Code)
	}
	w = authRequest(t, a, "POST", "/api/auth/login", creds, nil, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	c = w.Result().Cookies()[0]
	a.db.Exec("UPDATE sessions SET expires=0 WHERE token_hash=?", tokenHash(c.Value))
	if w := authRequest(t, a, "GET", "/api/state", nil, c, false); w.Code != 401 {
		t.Fatal("expired cookie allowed", w.Code)
	}
	for i := 0; i < 5; i++ {
		w = authRequest(t, a, "POST", "/api/auth/login", map[string]string{"username": "test-admin", "password": "wrong"}, nil, true)
		if w.Code != 401 {
			t.Fatal("rate before limit", w.Code)
		}
	}
	if w := authRequest(t, a, "POST", "/api/auth/login", creds, nil, true); w.Code != 429 {
		t.Fatal("not throttled", w.Code)
	}
}
