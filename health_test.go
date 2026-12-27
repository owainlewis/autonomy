package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const healthTestGrace = 2 * time.Minute
const healthTestStale = 65 * time.Minute

func healthFixture(t *testing.T) (*App, string) {
	t.Helper()
	// Opening the normal app creates a valid database, but never starts its
	// scheduler. The independent health reader must still see overdue state.
	path := filepath.Join(t.TempDir(), "receipt.db")
	a, err := openApp(path, "127.0.0.1:8796", testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.close)
	return a, path
}

func healthFor(t *testing.T, path string, at time.Time, lid string) (healthReport, healthLoop) {
	t.Helper()
	r := readHealth(path, at, healthTestGrace, healthTestStale)
	for _, l := range r.Loops {
		if l.ID == lid {
			return r, l
		}
	}
	t.Fatalf("missing loop: %+v", r)
	return r, healthLoop{}
}

func alertCode(l healthLoop, code string) bool {
	for _, a := range l.Alerts {
		if a.Code == code {
			return true
		}
	}
	return false
}

func seedReceipt(t *testing.T, a *App, lid, source, status string, started int64, finished *int64, version int, dry bool) string {
	t.Helper()
	rid := id()
	_, err := a.db.Exec("INSERT INTO runs(id,loop_id,started,finished,source,dry,status,output,version,executor,executor_digest) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
		rid, lid, started, finished, source, dry, status, "PRIVATE-fixture-output", version, "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	return rid
}

func TestHealthAwaitingPausedManualAndOverdue(t *testing.T) {
	a, path := healthFixture(t)
	lid := addLoop(t, a, "success", "schedule", false, true)
	paused := addLoop(t, a, "success", "schedule", false, false)
	manual := addLoop(t, a, "success", "manual", false, false)
	at := time.Now().Truncate(time.Second)
	if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", at.Unix(), lid); err != nil {
		t.Fatal(err)
	}
	r, l := healthFor(t, path, at.Add(healthTestGrace), lid)
	if r.exitCode() != 0 || l.State != "awaiting-receipt" || l.LastAttempt != nil || l.LastVerifiedEffect != nil {
		t.Fatalf("first run within grace must not claim healthy receipt: %+v %+v", r, l)
	}
	for _, want := range []struct{ id, state string }{{paused, "paused"}, {manual, "manual"}} {
		_, l := healthFor(t, path, at, want.id)
		if l.State != want.state || len(l.Alerts) != 0 {
			t.Fatalf("inactive state: %+v", l)
		}
	}
	r, l = healthFor(t, path, at.Add(healthTestGrace+time.Second), lid)
	if r.exitCode() != 1 || !alertCode(l, "overdue") || l.LastAttempt != nil {
		t.Fatalf("stopped scheduler/missing receipt not detected: %+v %+v", r, l)
	}
	_, again := healthFor(t, path, at.Add(healthTestGrace+time.Minute), lid)
	if again.Alerts[0].Key != l.Alerts[0].Key {
		t.Fatal("same overdue occurrence must retain its deduplication key")
	}
}

func TestHealthRealFailureRecoveryAndManualCannotMaskSchedule(t *testing.T) {
	a, path := healthFixture(t)
	lid := addLoop(t, a, "success", "schedule", false, true)
	// Simulate an executor removed after the loop was configured. No real
	// command executes on this path, but the ordinary claim/finish persists
	// the correct failure receipt.
	delete(a.cfg.Executors, "success")
	for i := 0; i < 2; i++ {
		if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid); err != nil {
			t.Fatal(err)
		}
		run, executor, err := a.claim(lid, "schedule", false)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.finish(run, executor); got.Status != "failed" {
			t.Fatalf("expected failure receipt: %+v", got)
		}
	}
	r, l := healthFor(t, path, time.Now(), lid)
	if r.exitCode() != 1 || !alertCode(l, "failed") || l.ConsecutiveScheduledFailures != 2 || l.LastExecutionSuccess != nil {
		t.Fatalf("failure not visible: %+v %+v", r, l)
	}
	// A separate manual success must not conceal a scheduled failure.
	a.cfg = testConfig(t)
	run, executor, err := a.claim(lid, "manual", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.finish(run, executor); got.Status != "succeeded" {
		t.Fatal("synthetic recovery did not execute successfully", got.Status)
	}
	r, l = healthFor(t, path, time.Now(), lid)
	if r.exitCode() != 1 || !alertCode(l, "failed") || l.LastAttempt.Status != "succeeded" || l.LastScheduled.Status != "failed" ||
		l.ConsecutiveFailures != 0 || l.ConsecutiveScheduledFailures != 2 {
		t.Fatalf("manual run hid scheduler failure: %+v %+v", r, l)
	}
	if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid); err != nil {
		t.Fatal(err)
	}
	run, executor, err = a.claim(lid, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.finish(run, executor); got.Status != "succeeded" {
		t.Fatal("synthetic scheduled recovery failed", got.Status)
	}
	r, l = healthFor(t, path, time.Now(), lid)
	if r.exitCode() != 0 || l.State != "execution-receipt" || l.LastExecutionSuccess.ID != run.ID ||
		l.ConsecutiveScheduledFailures != 0 || l.LastVerifiedEffect != nil {
		t.Fatalf("recovery not visible: %+v %+v", r, l)
	}
}

func TestHealthInterruptedTimeoutStaleAndRevision(t *testing.T) {
	a, path := healthFixture(t)
	at := time.Now().Truncate(time.Second)
	started, end := at.Unix()-10, at.Unix()-5
	for _, status := range []string{"interrupted", "timed-out"} {
		lid := addLoop(t, a, "success", "schedule", false, false)
		seedReceipt(t, a, lid, "schedule", status, started, &end, 1, false)
		r, l := healthFor(t, path, at, lid)
		if r.exitCode() != 1 || !alertCode(l, status) || l.Enabled {
			t.Fatalf("paused uncertainty hidden: %+v", l)
		}
	}
	stale := addLoop(t, a, "success", "schedule", false, true)
	seedReceipt(t, a, stale, "schedule", "running", at.Add(-healthTestStale-time.Second).Unix(), nil, 1, false)
	_, l := healthFor(t, path, at, stale)
	if !alertCode(l, "stale-running") {
		t.Fatalf("stale receipt not detected: %+v", l)
	}
	fresh := addLoop(t, a, "success", "schedule", false, true)
	seedReceipt(t, a, fresh, "schedule", "running", started, nil, 1, false)
	_, l = healthFor(t, path, at, fresh)
	if l.State != "running" || len(l.Alerts) != 0 {
		t.Fatalf("fresh receipt flagged: %+v", l)
	}
	dry := addLoop(t, a, "success", "schedule", true, true)
	seedReceipt(t, a, dry, "schedule", "dry-run", started, &end, 1, true)
	_, l = healthFor(t, path, at, dry)
	if l.State != "dry-run-receipt" || l.LastExecutionSuccess != nil {
		t.Fatalf("dry run claimed as real success: %+v", l)
	}
	if _, err := a.db.Exec("UPDATE loops SET version=2 WHERE id=?", dry); err != nil {
		t.Fatal(err)
	}
	_, l = healthFor(t, path, at, dry)
	if l.State != "awaiting-receipt" {
		t.Fatalf("old receipt falsely verified current revision: %+v", l)
	}
	invalid := addLoop(t, a, "success", "schedule", false, true)
	if _, err := a.db.Exec("UPDATE loops SET next_run=NULL WHERE id=?", invalid); err != nil {
		t.Fatal(err)
	}
	r, l := healthFor(t, path, at, invalid)
	if r.exitCode() != 2 || l.State != "unknown" || !alertCode(l, "missing-next-expected") {
		t.Fatalf("missing scheduler state falsely green: %+v %+v", r, l)
	}
}

func TestHealthReadOnlyAndRedacted(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "fixture.db")
	db, err := sql.Open("sqlite", plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Unix()
	if _, err = db.Exec("INSERT INTO systems VALUES('system','Synthetic','Fixture',''); INSERT INTO loops(id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation,enabled,dry,next_run) VALUES('loop','system','Synthetic','schedule',1,'fixture','PRIVATE-prompt','PRIVATE-authority','PRIVATE-eval',1,0,?)", at+60); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO runs(id,loop_id,started,finished,source,dry,status,output,version,executor,executor_digest) VALUES('run','loop',?,?,'schedule',0,'succeeded','PRIVATE-output',1,'fixture','')", at-3, at-1); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "receipt?with#characters.db")
	if err := os.Rename(plain, path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r := readHealth(path, time.Unix(at, 0), healthTestGrace, healthTestStale)
	if r.exitCode() != 0 || len(r.Loops) != 1 || r.Loops[0].State != "execution-receipt" {
		t.Fatalf("URI path/read-only fixture failed: %+v", r)
	}
	var out bytes.Buffer
	if err := writeHealth(&out, r, true); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(out.Bytes()) || strings.Contains(out.String(), "PRIVATE-") || strings.Contains(out.String(), path) {
		t.Fatal("health JSON exposed unrelated data:", out.String())
	}
	out.Reset()
	if err := writeHealth(&out, r, false); err != nil || strings.Contains(out.String(), "PRIVATE-") {
		t.Fatal("health human report exposed unrelated data:", out.String())
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("health modified SQLite contents", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("health created sidecars/locks", entries, err)
	}
}

func TestHealthUnavailableAndIncompleteDatabase(t *testing.T) {
	dir := t.TempDir()
	at := time.Now()
	missing := filepath.Join(dir, "missing.db")
	r := readHealth(missing, at, healthTestGrace, healthTestStale)
	if r.exitCode() != 2 || r.Error == "" {
		t.Fatal("missing database falsely green", r)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("health created missing DB", err)
	}
	bad := filepath.Join(dir, "bad.db")
	if err := os.WriteFile(bad, []byte("not SQLite"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := readHealth(bad, at, healthTestGrace, healthTestStale); r.exitCode() != 2 {
		t.Fatal("corrupt DB falsely green", r)
	}
	incomplete := filepath.Join(dir, "incomplete.db")
	db, err := sql.Open("sqlite", incomplete)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE loops(id,name,trigger,enabled,dry,version,next_run)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if r := readHealth(incomplete, at, healthTestGrace, healthTestStale); r.exitCode() != 2 {
		t.Fatal("missing receipt table falsely green for empty loops", r)
	}
}

func TestHealthLockedDatabaseIsUnknown(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "locked.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("ROLLBACK")
	r := readHealth(path, time.Now(), healthTestGrace, healthTestStale)
	if r.exitCode() != 2 || r.Error == "" {
		t.Fatal("locked DB falsely green", r)
	}
}

func TestHealthWALDoesNotCreateSidecars(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wal.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("PRAGMA journal_mode=WAL; " + schema); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := readHealth(path, time.Now(), healthTestGrace, healthTestStale)
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("watchdog changed WAL sidecars: before=%d after=%d status=%s", len(before), len(after), r.Status)
	}
	if r.exitCode() != 2 || !strings.Contains(r.Error, "journal mode") {
		t.Fatal("unsupported WAL mode must be unknown", r)
	}
}

func TestHealthOrphanRowsAndMissingSystemsAreUnknown(t *testing.T) {
	for _, tt := range []struct {
		name string
		stmt string
	}{
		{"orphan receipt with empty loops table", "INSERT INTO runs(id,loop_id,started,finished,source,dry,status,output,version,executor,executor_digest) VALUES('run','missing-loop',1,2,'schedule',0,'succeeded','PRIVATE-fixture-output',1,'fixture','')"},
		{"orphan loop", "INSERT INTO loops(id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation,enabled,dry,next_run) VALUES('loop','missing-system','Fixture','manual',0,'','','','',0,1,NULL)"},
		{"missing systems table", "DROP TABLE systems"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "orphan.db")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			db.SetMaxOpenConns(1)
			if _, err = db.Exec(schema); err != nil {
				t.Fatal(err)
			}
			// Model a damaged DB that did not enforce its foreign keys.
			if _, err = db.Exec("PRAGMA foreign_keys=OFF; " + tt.stmt); err != nil {
				t.Fatal(err)
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			r := readHealth(path, time.Now(), healthTestGrace, healthTestStale)
			if r.exitCode() != 2 || r.Error == "" || len(r.Loops) != 0 || strings.Contains(r.Error, "PRIVATE-") {
				t.Fatalf("damaged associations falsely green or exposed data: %+v", r)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("monitor modified damaged database", err)
			}
		})
	}
}

func TestHealthNonregularPathIsUnknown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-db")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	r := readHealth(path, time.Now(), healthTestGrace, healthTestStale)
	if r.exitCode() != 2 || !strings.Contains(r.Error, "regular file") {
		t.Fatal("nonregular database path falsely green", r)
	}
}

// Exercise the actual restart/tick/receipt path. Only the expected time is
// seeded to keep the independent stopped-scheduler fixture fast.
func TestHealthLateOccurrenceSurvivesRestart(t *testing.T) {
	a, path, cfg := testApp(t)
	defer func() { a.close() }()
	lid := addLoop(t, a, "success", "schedule", false, true)
	due := now() - int64((healthTestGrace+3*time.Minute)/time.Second)
	if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", due, lid); err != nil {
		t.Fatal(err)
	}
	_, before := healthFor(t, path, time.Now(), lid)
	_, again := healthFor(t, path, time.Now(), lid)
	if !alertCode(before, "overdue") || len(before.Alerts) != 1 || len(again.Alerts) != 1 || again.Alerts[0].Key != before.Alerts[0].Key {
		t.Fatalf("missed occurrence not stably visible: %+v %+v", before, again)
	}
	a.close()
	var err error
	a, err = openApp(path, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.tick()
	var rid string
	if err := a.db.QueryRow("SELECT id FROM runs WHERE loop_id=?", lid).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	if got := waitRun(t, a, rid); got.Status != "succeeded" {
		t.Fatalf("execution not successful: %+v", got)
	}
	report, after := healthFor(t, path, time.Now(), lid)
	if report.exitCode() != 1 || !alertCode(after, "overdue") ||
		len(after.Alerts) != 1 || after.Alerts[0].Key != before.Alerts[0].Key ||
		after.LastScheduled == nil || after.LastScheduled.ID != rid ||
		after.LastScheduled.ScheduledFor == nil || *after.LastScheduled.ScheduledFor != due ||
		after.UnrecoveredOverdue == nil || after.UnrecoveredOverdue.ID != rid ||
		after.LastVerifiedEffect != nil || after.NextExpected == nil || *after.NextExpected <= due {
		t.Fatalf("overdue evidence disappeared after restart: before=%+v after=%+v", before, after)
	}

	var count int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM runs WHERE loop_id=?", lid).Scan(&count); err != nil || count != 1 {
		t.Fatalf("coalescing unexpectedly replayed work: count=%d err=%v", count, err)
	}
	// An independently executed manual command and a later failed on-time
	// scheduled attempt are not scheduler recovery.
	run, executor, err := a.claim(lid, "manual", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.finish(run, executor); got.Status != "succeeded" || got.ScheduledFor != nil {
		t.Fatalf("manual receipt: %+v", got)
	}
	_, after = healthFor(t, path, time.Now(), lid)
	if !alertCode(after, "overdue") || after.UnrecoveredOverdue.ID != rid {
		t.Fatalf("manual run cleared overdue: %+v", after)
	}
	delete(a.cfg.Executors, "success")
	if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid); err != nil {
		t.Fatal(err)
	}
	run, executor, err = a.claim(lid, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.finish(run, executor); got.Status != "failed" {
		t.Fatalf("negative fixture: %+v", got)
	}
	_, after = healthFor(t, path, time.Now(), lid)
	if !alertCode(after, "failed") || !alertCode(after, "overdue") || after.UnrecoveredOverdue.ID != rid {
		t.Fatalf("failed attempt hid late occurrence: %+v", after)
	}
	// Pausing a schedule is not proof of recovery.
	l, err := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
	if err != nil {
		t.Fatal(err)
	}
	l.Enabled = false
	a.cfg = testConfig(t)
	if _, err := a.loopSave(l, false); err != nil {
		t.Fatal(err)
	}
	_, after = healthFor(t, path, time.Now(), lid)
	if after.Enabled || !alertCode(after, "overdue") {
		t.Fatalf("pause hid late occurrence: %+v", after)
	}
	l.Enabled = true
	if _, err := a.loopSave(l, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid); err != nil {
		t.Fatal(err)
	}
	run, executor, err = a.claim(lid, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.finish(run, executor); got.Status != "succeeded" {
		t.Fatalf("recovery fixture: %+v", got)
	}
	report, after = healthFor(t, path, time.Now(), lid)
	if report.exitCode() != 0 || after.UnrecoveredOverdue != nil || after.LastVerifiedEffect != nil {
		t.Fatalf("on-time schedule did not recover health: %+v", after)
	}
	// The original evidence remains after recovery and another reopen.
	a.close()
	a, err = openApp(path, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := scanRun(a.db.QueryRow("SELECT "+runCols+" FROM runs WHERE id=?", rid))
	if err != nil || stored.ScheduledFor == nil || *stored.ScheduledFor != due || stored.Status != "succeeded" {
		t.Fatalf("durable occurrence lost: %+v %v", stored, err)
	}
}

func TestHealthUnobservedLateDryOccurrence(t *testing.T) {
	a, path, _ := testApp(t)
	defer a.close()
	lid := addLoop(t, a, "success", "schedule", true, true)
	due := now() - 300
	if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", due, lid); err != nil {
		t.Fatal(err)
	}
	// No watchdog observation before admission. The original due time
	// must be persisted by the scheduler, not inferred by an adapter.
	run, e, err := a.claim(lid, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.finish(run, e); got.Status != "dry-run" || got.ScheduledFor == nil || *got.ScheduledFor != due {
		t.Fatalf("wrong receipt: %+v", got)
	}
	report, l := healthFor(t, path, time.Now(), lid)
	if report.exitCode() != 1 || !alertCode(l, "overdue") || l.UnrecoveredOverdue == nil || *l.UnrecoveredOverdue.ScheduledFor != due || l.LastExecutionSuccess != nil || l.LastVerifiedEffect != nil {
		t.Fatalf("unobserved late dry admission not visible: %+v", l)
	}
	if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid); err != nil {
		t.Fatal(err)
	}
	run, e, err = a.claim(lid, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.finish(run, e); got.Status != "dry-run" {
		t.Fatal(got.Status)
	}
	report, l = healthFor(t, path, time.Now(), lid)
	if report.exitCode() != 0 || l.State != "dry-run-receipt" || l.UnrecoveredOverdue != nil || l.LastExecutionSuccess != nil || l.LastVerifiedEffect != nil {
		t.Fatalf("dry scheduling recovery claimed effect or failed: %+v", l)
	}
}

func TestScheduledForLegacyMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(schema, ",scheduled_for INTEGER", "", 1)
	if _, err = db.Exec(legacy); err != nil {
		t.Fatal(err)
	}
	at := now()
	if _, err = db.Exec("INSERT INTO systems VALUES('sys','Fixture','Goal',''); INSERT INTO loops(id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation,enabled,dry,next_run) VALUES('loop','sys','Fixture','schedule',1,'success','','','',1,0,?)", at+60); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO runs(id,loop_id,started,finished,source,dry,status,output,version,executor,executor_digest,exit_code) VALUES('legacy','loop',?,?,'schedule',0,'succeeded','old-output',1,'success','old-digest',0)", at-8, at-5); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if report := readHealth(path, time.Now(), healthTestGrace, healthTestStale); report.exitCode() != 2 {
		t.Fatalf("unmigrated predecessor must be unknown: %+v", report)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("read-only health changed legacy db")
	}
	cfg := testConfig(t)
	a, err := openApp(path, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { a.close() }()
	old, err := scanRun(a.db.QueryRow("SELECT " + runCols + " FROM runs WHERE id='legacy'"))
	if err != nil || old.ScheduledFor != nil || old.Output != "old-output" || old.ExitCode == nil || *old.ExitCode != 0 {
		t.Fatalf("legacy receipt changed: %+v %v", old, err)
	}
	_, l := healthFor(t, path, time.Now(), "loop")
	if l.LastScheduled == nil || l.LastScheduled.ScheduledFor != nil || l.UnrecoveredOverdue != nil {
		t.Fatalf("invented legacy occurrence: %+v", l)
	}
	due := now() - 300
	if _, err = a.db.Exec("UPDATE loops SET next_run=? WHERE id='loop'", due); err != nil {
		t.Fatal(err)
	}
	run, e, err := a.claim("loop", "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := a.finish(run, e); got.Status != "succeeded" {
		t.Fatal(got.Status)
	}
	a.close()
	a, err = openApp(path, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, l = healthFor(t, path, time.Now(), "loop")
	if l.UnrecoveredOverdue == nil || l.UnrecoveredOverdue.ScheduledFor == nil || *l.UnrecoveredOverdue.ScheduledFor != due {
		t.Fatalf("new occurrence lost on migration reopen: %+v", l)
	}
	old, err = scanRun(a.db.QueryRow("SELECT " + runCols + " FROM runs WHERE id='legacy'"))
	if err != nil || old.ScheduledFor != nil {
		t.Fatalf("legacy timestamp changed on second open: %+v %v", old, err)
	}
}

// Pending and admitted checks must agree at the persisted Unix-second
// precision. A subsecond poll cannot prove a whole extra second elapsed.
func TestHealthOverdueStoredSecondBoundary(t *testing.T) {
	for _, grace := range []time.Duration{2 * time.Minute, 1500 * time.Millisecond, 0} {
		t.Run(grace.String(), func(t *testing.T) {
			a, path, _ := testApp(t)
			defer a.close()
			due := now() - 600
			boundary := time.Unix(due+int64(grace/time.Second)+1, 0)
			lookup := func(at time.Time, lid string) healthLoop {
				t.Helper()
				r := readHealth(path, at, grace, healthTestStale)
				for _, l := range r.Loops {
					if l.ID == lid {
						return l
					}
				}
				t.Fatal(r)
				return healthLoop{}
			}
			pending := func() string {
				t.Helper()
				lid := addLoop(t, a, "success", "schedule", false, true)
				if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", due, lid); err != nil {
					t.Fatal(err)
				}
				return lid
			}
			admitAt := func(lid string, started int64) {
				t.Helper()
				// Fixed-clock fixture. The real claim/finish path is
				// separately tested by TestHealthLateOccurrenceSurvivesRestart.
				id := seedReceipt(t, a, lid, "schedule", "succeeded", started, &started, 1, false)
				if _, err := a.db.Exec("UPDATE runs SET scheduled_for=? WHERE id=?", due, id); err != nil {
					t.Fatal(err)
				}
				if _, err := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", started+60, lid); err != nil {
					t.Fatal(err)
				}
			}
			early := pending()
			at := boundary.Add(-time.Nanosecond)
			if got := lookup(at, early); len(got.Alerts) != 0 {
				t.Fatalf("fractional pending alert cannot be retained at stored-second precision: %+v", got)
			}
			admitAt(early, at.Unix())
			if got := lookup(at, early); len(got.Alerts) != 0 {
				t.Fatalf("within-boundary admission became overdue: %+v", got)
			}
			late := pending()
			before := lookup(boundary, late)
			if len(before.Alerts) != 1 || !alertCode(before, "overdue") {
				t.Fatalf("boundary did not alert: %+v", before)
			}
			admitAt(late, boundary.Unix())
			after := lookup(boundary, late)
			if len(after.Alerts) != 1 || after.Alerts[0].Key != before.Alerts[0].Key || after.UnrecoveredOverdue == nil {
				t.Fatalf("boundary admission lost overdue key: before=%+v after=%+v", before, after)
			}
		})
	}
}
