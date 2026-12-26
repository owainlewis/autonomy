package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testSpec = `apiVersion: autonomy/v1
kind: System
metadata:
  id: local-proof
spec:
  name: Local proof
  goal: Verify harmless receipts
  loops:
    - id: synthetic-success
      name: Synthetic success
      trigger:
        type: manual
      script:
        ref: Synthetic success
      enabled: false
      dryRun: true
      authority: Local fixture only
      evaluation: Exit zero
      secretRefs: []
`

func TestSpecValidationAndStableIDs(t *testing.T) {
	cfg := Config{Executors: map[string]Executor{"Synthetic success": {}}}
	first, e := parseSystemSpec([]byte(testSpec), cfg)
	if e != nil {
		t.Fatal(e)
	}
	second, e := parseSystemSpec([]byte(strings.Replace(testSpec, "Local proof", "Renamed proof", 1)), cfg)
	if e != nil {
		t.Fatal(e)
	}
	if first.ID != second.ID || first.Loops[0].ID != second.Loops[0].ID || first.ID == first.Loops[0].ID {
		t.Fatal("unstable namespace")
	}
	if first.Loops[0].Enabled || !first.Loops[0].Dry {
		t.Fatal("unsafe defaults")
	}
	scheduled, e := parseSystemSpec([]byte(strings.Replace(testSpec, "type: manual", "type: schedule\n        intervalMinutes: 60", 1)), cfg)
	if e != nil || scheduled.Loops[0].Interval != 60 || scheduled.Loops[0].Enabled || !scheduled.Loops[0].Dry {
		t.Fatal("valid paused schedule rejected")
	}
	for _, bad := range []string{
		strings.Replace(testSpec, "enabled: false", "enabled: true", 1),
		strings.Replace(testSpec, "enabled: false", "enabled: off", 1),
		strings.Replace(testSpec, "dryRun: true", "dryRun: on", 1),
		strings.Replace(testSpec, "goal: Verify harmless receipts", "goal: 123", 1),
		strings.Replace(testSpec, "goal: Verify harmless receipts", "goal: true", 1),
		strings.Replace(testSpec, "goal: Verify harmless receipts", "goal: !other Verify harmless receipts", 1),
		strings.Replace(testSpec, "type: manual", "type: schedule\n        intervalMinutes: null", 1),
		strings.Replace(testSpec, "type: manual", "type: manual\n        intervalMinutes: 0", 1),
		strings.Replace(testSpec, "dryRun: true", "dryRun: false", 1),
		strings.Replace(testSpec, "      dryRun: true\n", "", 1),
		strings.Replace(testSpec, "secretRefs: []", "secretRefs: [TOKEN]", 1),
		strings.Replace(testSpec, "ref: Synthetic success", "ref: unknown", 1),
		strings.Replace(testSpec, "ref: Synthetic success", "ref: Synthetic success\n        path: /bin/sh", 1),
		strings.Replace(testSpec, "goal: Verify harmless receipts", "goal: &x Verify harmless receipts", 1),
		testSpec + "\n---\n" + testSpec,
		testSpec + strings.Repeat(" ", maxSpecBytes),
		testSpec + strings.Split(testSpec, "    - id:")[1],
		strings.Replace(testSpec, "type: manual", "type: schedule", 1),
		strings.Replace(testSpec, "type: manual", "type: manual\n        intervalMinutes: 3", 1),
	} {
		if _, e := parseSystemSpec([]byte(bad), cfg); e == nil {
			t.Fatalf("invalid spec accepted")
		}
	}
	duplicate := testSpec + "    - id:" + strings.Split(testSpec, "    - id:")[1]
	if _, e := parseSystemSpec([]byte(duplicate), cfg); e == nil {
		t.Fatal("duplicate loop ID accepted")
	}
	duplicateName := testSpec + "    - id:" + strings.Replace(strings.Split(testSpec, "    - id:")[1], "synthetic-success", "another-id", 1)
	if _, e := parseSystemSpec([]byte(duplicateName), cfg); e == nil {
		t.Fatal("duplicate loop name accepted")
	}

}

func TestPlanReadOnlyAndDrift(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture ?#.sqlite3")
	fixtureURI := url.URL{Scheme: "file", Path: path}
	db, e := sql.Open("sqlite", fixtureURI.String())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(schema); e != nil {
		t.Fatal(e)
	}
	cfg := Config{Executors: map[string]Executor{"Synthetic success": {}}}
	want, e := parseSystemSpec([]byte(testSpec), cfg)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("INSERT INTO systems VALUES(?,?,?,?)", want.ID, want.Name, "Old goal", ""); e != nil {
		t.Fatal(e)
	}
	l := want.Loops[0]
	if _, e = db.Exec("INSERT INTO loops(id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation,enabled,dry) VALUES(?,?,?,?,?,?,?,?,?,?,?)", l.ID, want.ID, l.Name, l.Trigger, 0, l.Executor, l.Definition, l.Authority, l.Evaluation, 1, 0); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("INSERT INTO loops(id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation) VALUES(?,?,?,?,?,?,?,?,?)", "unmanaged", want.ID, "Keep me", "manual", 0, "", "", "", ""); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("INSERT INTO runs(id,loop_id,started,source,dry,status,output,version,executor,executor_digest) VALUES(?,?,?,?,?,?,?,?,?,?)", "existing-receipt", l.ID, 1, "manual", 0, "succeeded", "fixture", 1, l.Executor, "fixture"); e != nil {
		t.Fatal(e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	before, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	current, e := readPlanState(path)
	if e != nil {
		t.Fatal(e)
	}
	plan := makeSpecPlan([]byte(testSpec), want, current)
	if !plan.ReadOnly || len(plan.Changes) != 3 || plan.Changes[0].Action != "review-update" || plan.Changes[1].Action != "review-update" || plan.Changes[2].Action != "preserve-unmanaged" {
		t.Fatalf("unexpected plan %+v", plan)
	}
	if strings.Join(plan.Changes[1].Fields, ",") != "enabled,dry" {
		t.Fatalf("expected authority drift: %+v", plan.Changes[1])
	}
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(before, after) {
		t.Fatal("plan altered DB")
	}
	if _, e = readPlanState(filepath.Join(dir, "missing.sqlite3")); e == nil {
		t.Fatal("missing database accepted")
	}
	if _, e = os.Stat(filepath.Join(dir, "missing.sqlite3")); !os.IsNotExist(e) {
		t.Fatal("plan created database")
	}
	create := makeSpecPlan([]byte(testSpec), want, nil)
	if len(create.Changes) != 2 || create.Changes[0].Action != "create" || create.Changes[1].Action != "create" {
		t.Fatal("expected create preview")
	}
	unchanged := makeSpecPlan([]byte(testSpec), want, []System{want})
	if unchanged.Changes[0].Action != "unchanged" || unchanged.Changes[1].Action != "unchanged" {
		t.Fatal("expected unchanged")
	}
}

func TestPlanDatabaseLockedOrInvalid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "locked.sqlite3")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("ROLLBACK")
	start := time.Now()
	if _, err = readPlanState(path); err == nil {
		t.Fatal("exclusive lock not detected")
	}
	if time.Since(start) > planDBTimeout+time.Second {
		t.Fatal("locked DB plan exceeded time bound")
	}
	bad := filepath.Join(dir, "invalid.sqlite3")
	if err := os.WriteFile(bad, []byte("not sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	if _, err = readPlanState(bad); err == nil {
		t.Fatal("invalid DB accepted")
	}
	if time.Since(start) > planDBTimeout+time.Second {
		t.Fatal("invalid DB plan exceeded time bound")
	}
}

func TestPlanRejectsWALOrphansAndFIFO(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "wal.sqlite3")
	db, e := sql.Open("sqlite", walPath)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(schema + "PRAGMA journal_mode=WAL"); e != nil {
		t.Fatal(e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	before, e := os.ReadDir(dir)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = readPlanState(walPath); e == nil || !strings.Contains(e.Error(), "WAL") {
		t.Fatal("WAL database not explicitly rejected")
	}
	after, e := os.ReadDir(dir)
	if e != nil || len(before) != len(after) {
		t.Fatal("WAL planning created sidecars")
	}
	for i := range before {
		if before[i].Name() != after[i].Name() {
			t.Fatal("WAL planning changed directory contents")
		}
	}
	orphan := filepath.Join(dir, "orphan.sqlite3")
	db, e = sql.Open("sqlite", orphan)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(schema + "PRAGMA foreign_keys=OFF"); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("INSERT INTO loops(id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation) VALUES(?,?,?,?,?,?,?,?,?)", "orphan", "missing", "Orphan", "manual", 0, "", "", "", ""); e != nil {
		t.Fatal(e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = readPlanState(orphan); e == nil || !strings.Contains(e.Error(), "orphan") {
		t.Fatal("orphan database not rejected")
	}
	fifo := filepath.Join(dir, "input.yaml")
	if e = syscall.Mkfifo(fifo, 0600); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- runPlan([]string{"-spec", fifo, "-config", "unused.json"}, &bytes.Buffer{}) }()
	select {
	case e = <-done:
		if e == nil {
			t.Fatal("FIFO accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("FIFO plan blocked")
	}
}

func TestPlanRejectsIncompleteEmptyDefinitionsSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "partial.sqlite3")
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("CREATE TABLE systems(id TEXT, name TEXT, goal TEXT, description TEXT); CREATE TABLE loops(system_id TEXT)"); e != nil {
		t.Fatal(e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	before, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = readPlanState(path); e == nil {
		t.Fatal("partial loops definition table accepted")
	}
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(before, after) {
		t.Fatal("database changed")
	}
}

func TestPlanRejectsUnknownCommand(t *testing.T) {
	const marker = "AUTONOMY_TEST_UNKNOWN_COMMAND"
	if os.Getenv(marker) == "1" {
		flag.CommandLine = flag.NewFlagSet("autonomy", flag.ExitOnError)
		os.Args = []string{"autonomy", "-db", "unexpected.sqlite3", "-listen", "127.0.0.1:0", "pla"}
		main()
		os.Exit(0)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPlanRejectsUnknownCommand$")
	cmd.Env = append(os.Environ(), marker+"=1")
	cmd.Dir = dir
	out, e := cmd.CombinedOutput()
	if e == nil || !bytes.Contains(out, []byte("unexpected positional argument")) {
		t.Fatalf("unrecognized CLI fell through: %v %s", e, out)
	}
	if _, e = os.Stat(filepath.Join(dir, "unexpected.sqlite3")); !os.IsNotExist(e) {
		t.Fatal("unknown command created database")
	}
}

func TestPlanCLI(t *testing.T) {
	dir := t.TempDir()
	spec := filepath.Join(dir, "system.yaml")
	config := filepath.Join(dir, "config.json")
	if e := os.WriteFile(spec, []byte(testSpec), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(config, []byte(`{"executors":{"Synthetic success":{"path":"/usr/bin/printf","dir":"/tmp","timeout_seconds":5}}}`), 0600); e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	if e := runPlan([]string{"-spec", spec, "-config", config}, &out); e != nil {
		t.Fatal(e)
	}
	var p specPlan
	if e := json.Unmarshal(out.Bytes(), &p); e != nil || !p.ReadOnly || len(p.Changes) != 2 {
		t.Fatalf("unexpected output: %s", out.String())
	}
}
