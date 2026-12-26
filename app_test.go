package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testConfig(t *testing.T) Config {
	dir := t.TempDir()
	return Config{Executors: map[string]Executor{
		"success": {Path: "/bin/sh", Args: []string{"-c", "printf 'synthetic-success'"}, Dir: dir, TimeoutSeconds: 2},
		"failure": {Path: "/bin/sh", Args: []string{"-c", "printf 'synthetic-failure' >&2; exit 7"}, Dir: dir, TimeoutSeconds: 2},
		"slow":    {Path: "/bin/sh", Args: []string{"-c", "sleep 2; printf too-late"}, Dir: dir, TimeoutSeconds: 1, Environment: []string{"PATH"}},
	}}
}
func testApp(t *testing.T) (*App, string, Config) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test.db")
	cfg := testConfig(t)
	a, e := openApp(p, "127.0.0.1:8796", cfg)
	if e != nil {
		t.Fatal(e)
	}
	return a, p, cfg
}
func addLoop(t *testing.T, a *App, executor, trigger string, dry, enabled bool) string {
	t.Helper()
	s, e := a.systemSave(System{Name: "Fixture", Goal: "Test"}, true)
	if e != nil {
		t.Fatal(e)
	}
	l, e := a.loopSave(Loop{SystemID: s, Name: "Synthetic", Trigger: trigger, Interval: 1, Executor: executor, Dry: dry, Enabled: enabled}, true)
	if e != nil {
		t.Fatal(e)
	}
	return l
}
func waitRun(t *testing.T, a *App, rid string) Run {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		r, e := scanRun(a.db.QueryRow("SELECT "+runCols+" FROM runs WHERE id=?", rid))
		if e == nil && r.Status != "running" {
			return r
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("run did not finish")
	return Run{}
}
func request(t *testing.T, a *App, method, path string, payload any, origin bool) *httptest.ResponseRecorder {
	t.Helper()
	var data io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		data = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, "http://127.0.0.1:8796"+path, data)
	r.RemoteAddr = "127.0.0.1:12345"
	session := httptest.NewRecorder()
	if e := a.issueSession(session); e != nil {
		t.Fatal(e)
	}
	for _, c := range session.Result().Cookies() {
		r.AddCookie(c)
	}
	if origin {
		r.Header.Set("Origin", "http://127.0.0.1:8796")
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	return w
}
func TestManualAndPersistence(t *testing.T) {
	a, path, cfg := testApp(t)
	s, e := a.state()
	if e != nil || len(s) != 0 {
		t.Fatalf("fresh database must start empty: %v %v", s, e)
	}
	sid, err := a.systemSave(System{Name: "Default fixture", Goal: "Verify safe defaults"}, true)
	if err != nil {
		t.Fatal(err)
	}
	wDefault := request(t, a, "POST", "/api/loops", map[string]any{"system_id": sid, "name": "Default loop", "trigger": "manual"}, true)
	if wDefault.Code != 200 {
		t.Fatal(wDefault.Code, wDefault.Body.String())
	}
	var defaultID map[string]string
	json.Unmarshal(wDefault.Body.Bytes(), &defaultID)
	lDefault, err := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", defaultID["id"]))
	if err != nil || lDefault.Enabled || !lDefault.Dry {
		t.Fatal("unsafe default", lDefault, err)
	}
	lid := addLoop(t, a, "success", "manual", true, false)
	w := request(t, a, "POST", "/api/loops/"+lid+"/run", map[string]bool{"dry": false}, true)
	if w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var r Run
	json.Unmarshal(w.Body.Bytes(), &r)
	r = waitRun(t, a, r.ID)
	if r.Status != "succeeded" || !strings.Contains(r.Output, "synthetic-success") || r.Version != 1 || r.ExecutorDigest == "" || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatalf("bad receipt %+v", r)
	}
	if _, e = openApp(path, "127.0.0.1:8796", cfg); e == nil {
		t.Fatal("second instance acquired DB")
	}
	a.close()
	a, e = openApp(path, "127.0.0.1:8796", cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer a.close()
	w = request(t, a, "GET", "/api/runs/"+r.ID, nil, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "synthetic-success") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestFailureAndTimeout(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	for _, x := range []struct{ n, status, output string }{{"failure", "failed", "synthetic-failure"}, {"slow", "timed-out", "timed out"}} {
		lid := addLoop(t, a, x.n, "manual", false, false)
		r, e, err := a.claim(lid, "manual", false)
		if err != nil {
			t.Fatal(err)
		}
		go a.finish(r, e)
		r = waitRun(t, a, r.ID)
		if r.Status != x.status || !strings.Contains(r.Output, x.output) {
			t.Fatalf("bad receipt %+v", r)
		}
	}
}
func TestSchedulerAndOverlap(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	lid := addLoop(t, a, "slow", "schedule", false, true)
	if _, e := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid); e != nil {
		t.Fatal(e)
	}
	a.tick()
	a.tick()
	if _, _, e := a.claim(lid, "manual", false); e != errBusy {
		t.Fatalf("overlap: %v", e)
	}
	var rid string
	if e := a.db.QueryRow("SELECT id FROM runs WHERE loop_id=? AND source='schedule'", lid).Scan(&rid); e != nil {
		t.Fatal(e)
	}
	r := waitRun(t, a, rid)
	if r.Source != "schedule" || r.Status != "timed-out" {
		t.Fatal(r)
	}
	var n int
	var next sql.NullInt64
	var enabled bool
	a.db.QueryRow("SELECT COUNT(*) FROM runs WHERE loop_id=?", lid).Scan(&n)
	a.db.QueryRow("SELECT next_run,enabled FROM loops WHERE id=?", lid).Scan(&next, &enabled)
	if n != 1 || next.Valid || enabled {
		t.Fatalf("count %d, next %v, enabled %v", n, next, enabled)
	}
}
func TestDryRunAndRequestGuards(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	lid := addLoop(t, a, "", "manual", true, false)
	r, e, err := a.claim(lid, "manual", true)
	if err != nil {
		t.Fatal(err)
	}
	r = a.finish(r, e)
	if r.Status != "dry-run" || !strings.Contains(r.Output, "no command") {
		t.Fatal(r)
	}
	if _, _, e := a.claim(lid, "manual", false); e == nil {
		t.Fatal("unconfigured real run accepted")
	}
	if w := request(t, a, "POST", "/api/loops/"+lid+"/run", map[string]bool{"dry": false}, false); w.Code != 403 {
		t.Fatalf("origin %d", w.Code)
	}
	if w := request(t, a, "POST", "/api/loops/"+lid+"/run", map[string]any{"dry": false, "command": "evil"}, true); w.Code != 400 {
		t.Fatalf("arbitrary command %d", w.Code)
	}
	rreq := httptest.NewRequest(http.MethodGet, "http://evil.example:8796/api/state", nil)
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, rreq)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}
func TestCrashRecovery(t *testing.T) {
	a, path, cfg := testApp(t)
	lid := addLoop(t, a, "success", "schedule", false, true)
	a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid)
	// Simulate a persisted claim from a process that died before outcome commit.
	_, e := a.db.Exec("INSERT INTO runs(id,loop_id,started,finished,source,dry,status,output,version,executor,executor_digest) VALUES(?,?,?,?,?,?,?,?,?,?,?)", "prior", lid, now(), nil, "manual", false, "running", "", 1, "success", "digest")
	if e != nil {
		t.Fatal(e)
	}
	a.close()
	a, e = openApp(path, "127.0.0.1:8796", cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer a.close()
	r, e := scanRun(a.db.QueryRow("SELECT " + runCols + " FROM runs WHERE id='prior'"))
	if e != nil || r.Status != "interrupted" {
		t.Fatal(r, e)
	}
	l, e := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
	if e != nil || l.Enabled || l.Next != nil {
		t.Fatal("interrupted loop not paused", l, e)
	}
	a.tick()
	var n int
	a.db.QueryRow("SELECT COUNT(*) FROM runs WHERE loop_id=?", lid).Scan(&n)
	if n != 1 {
		t.Fatal("uncertain loop reran")
	}
}
func TestBoundedLogsAndConfig(t *testing.T) {
	c := &capped{}
	n, e := c.Write(bytes.Repeat([]byte("x"), 50000))
	if n != 50000 || e != nil || len(c.String()) > 32800 || !strings.Contains(c.String(), "truncated") {
		t.Fatal("unbounded output")
	}
	p := filepath.Join(t.TempDir(), "invalid.json")
	os.WriteFile(p, []byte(`{"executors":{"bad":{"path":"relative","dir":"/tmp","timeout_seconds":1}}}`), 0600)
	if _, e = loadConfig(p); e == nil {
		t.Fatal("relative executable accepted")
	}
	st, out, code := execute(context.Background(), Executor{Path: "/no/such/program", Dir: "/tmp", TimeoutSeconds: 1}, nil)
	if st != "failed" || out == "" || code != nil {
		t.Fatal(st, out)
	}
}

func TestScheduledSuccess(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	lid := addLoop(t, a, "success", "schedule", false, true)
	if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid); err != nil {
		t.Fatal(err)
	}
	// Run the same scheduler tick used by the service.
	a.tick()
	var rid string
	if err := a.db.QueryRow("SELECT id FROM runs WHERE loop_id=? AND source='schedule'", lid).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	r := waitRun(t, a, rid)
	if r.Status != "succeeded" || !strings.Contains(r.Output, "synthetic-success") {
		t.Fatal(r)
	}
}

func TestIncrementalLogsAndExitCode(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	a.cfg.Executors["stream"] = Executor{Path: "/bin/sh", Args: []string{"-c", "printf 'first-line\n'; sleep 2; printf 'last-line\n' >&2; exit 7"}, Dir: t.TempDir(), TimeoutSeconds: 5, Environment: []string{"PATH"}}
	lid := addLoop(t, a, "stream", "manual", false, false)
	r, e, err := a.claim(lid, "manual", false)
	if err != nil {
		t.Fatal(err)
	}
	go a.finish(r, e)
	deadline := time.Now().Add(1500 * time.Millisecond)
	seen := false
	for time.Now().Before(deadline) {
		v, err := scanRun(a.db.QueryRow("SELECT "+runCols+" FROM runs WHERE id=?", r.ID))
		if err == nil && v.Status == "running" && strings.Contains(v.Output, "first-line") {
			seen = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !seen {
		t.Fatal("first output was not persisted before completion")
	}
	r = waitRun(t, a, r.ID)
	if r.Status != "failed" || r.ExitCode == nil || *r.ExitCode != 7 || !strings.Contains(r.Output, "last-line") {
		t.Fatal(r)
	}
}

func TestExitCodeMigration(t *testing.T) {
	p := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(strings.Replace(schema, ",exit_code INTEGER", "", 1)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	a, err := openApp(p, "127.0.0.1:8796", testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	l := addLoop(t, a, "success", "manual", true, false)
	r, e, err := a.claim(l, "manual", true)
	if err != nil {
		t.Fatal(err)
	}
	r = a.finish(r, e)
	if r.ExitCode != nil || r.Status != "dry-run" {
		t.Fatal(r)
	}
}

func TestParentExitTerminatesBackgroundGroup(t *testing.T) {
	for _, redirect := range []bool{false, true} {
		name := "holding-pipes"
		if redirect {
			name = "redirected-pipes"
		}
		t.Run(name, func(t *testing.T) {
			a, _, _ := testApp(t)
			defer a.close()
			dir := t.TempDir()
			marker := filepath.Join(dir, "must-not-run")
			shell := "(sleep 1; printf escaped > \"$1\") &"
			if redirect {
				shell = "(sleep 1; printf escaped > \"$1\") >/dev/null 2>&1 &"
			}
			a.cfg.Executors["background"] = Executor{Path: "/bin/sh", Args: []string{"-c", shell, "sh", marker}, Dir: dir, TimeoutSeconds: 5, Environment: []string{"PATH"}}
			lid := addLoop(t, a, "background", "schedule", false, true)
			if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			a.tick()
			var rid string
			if err := a.db.QueryRow("SELECT id FROM runs WHERE loop_id=?", lid).Scan(&rid); err != nil {
				t.Fatal(err)
			}
			r := waitRun(t, a, rid)
			if r.Status != "interrupted" || !strings.Contains(r.Output, "process-group") {
				t.Fatalf("uncertain child not recorded: %+v", r)
			}
			if time.Since(start) > 2*time.Second {
				t.Fatalf("waited too long for background child: %v", time.Since(start))
			}
			// The child would create this marker after one second if it survived.
			time.Sleep(1200 * time.Millisecond)
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("background child survived: %v", err)
			}
			l, err := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
			if err != nil || l.Enabled || l.Next != nil {
				t.Fatal("uncertain side effect did not pause", l, err)
			}
		})
	}
}

func TestConfiguredPromptAndDrift(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	dir := t.TempDir()
	p := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(p, []byte("Return PONG only.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	e := Executor{Path: "/bin/cat", Args: []string{p}, Dir: dir, TimeoutSeconds: 2, PromptFile: p, RuntimeInput: "None; synthetic fixture."}
	if err := loadPrompt(&e); err != nil {
		t.Fatal(err)
	}
	if e.PromptTemplate != "Return PONG only.\n" || len(e.PromptSHA) != 64 {
		t.Fatal("prompt metadata missing")
	}
	a.cfg.Executors["prompt"] = e
	w := request(t, a, "GET", "/api/state", nil, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Return PONG only.") || !strings.Contains(w.Body.String(), e.PromptSHA) {
		t.Fatal(w.Code, w.Body.String())
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	os.WriteFile(outside, []byte("not allowed"), 0600)
	escaped := e
	escaped.PromptFile = outside
	if err := loadPrompt(&escaped); err == nil {
		t.Fatal("prompt outside configured working directory accepted")
	}
	lid := addLoop(t, a, "prompt", "manual", false, true)
	if err := os.WriteFile(p, []byte("Changed after startup."), 0600); err != nil {
		t.Fatal(err)
	}
	r, ex, err := a.claim(lid, "manual", false)
	if err != nil {
		t.Fatal(err)
	}
	r = a.finish(r, ex)
	if r.Status != "failed" || r.ExitCode != nil || !strings.Contains(r.Output, "no command executed") {
		t.Fatal(r)
	}
	l, err := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
	if err != nil || l.Enabled {
		t.Fatal("drift not paused", l, err)
	}
}
