package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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
	for _, bad := range []string{
		strings.Replace(testSpec, "enabled: false", "enabled: true", 1),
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
