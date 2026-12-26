package main

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

func liveGrant(t *testing.T, a *App, sid string, maxLoops, cap int) (string, string) {
	t.Helper()
	w := request(t, a, "POST", "/api/missions/"+sid+"/agents", map[string]any{"name": "scheduled fixture", "ttl_minutes": 4320, "executors": []string{"success"}, "can_manage_draft_loops": true, "max_loops": maxLoops, "min_interval_minutes": 5, "allow_execute": true, "max_real_runs_per_day": cap}, true)
	mustStatus(t, w, 201)
	var x map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &x); err != nil {
		t.Fatal(err)
	}
	if x["allow_execute"] != true || int(x["max_real_runs_per_day"].(float64)) != cap {
		t.Fatal(x)
	}
	return x["id"].(string), x["token"].(string)
}
func liveDraft(t *testing.T, a *App, token, key string) string {
	t.Helper()
	in := directInput(key)
	in["definition"].(map[string]any)["interval_min"] = 5
	w := agentReq(a, "POST", "/api/agent/loops", token, in, "")
	mustStatus(t, w, 200)
	return decodeProposal(t, w).AppliedLoopID
}
func activation(t *testing.T, a *App, token, lid, key string, version, expected int) MissionProposal {
	t.Helper()
	w := agentReq(a, "POST", "/api/agent/loops/"+lid+"/activate", token, activationInput{RequestID: key, ExpectedVersion: version}, "")
	mustStatus(t, w, expected)
	if expected == 200 {
		return decodeProposal(t, w)
	}
	return MissionProposal{}
}
func readLive(t *testing.T, a *App, lid string) (Loop, LiveBinding) {
	t.Helper()
	l, e := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
	if e != nil {
		t.Fatal(e)
	}
	b, e := bindingFrom(a.db.QueryRow("SELECT "+liveBindingCols+" FROM mission_live_bindings WHERE loop_id=?", lid))
	if e != nil {
		t.Fatal(e)
	}
	return l, b
}
func dueLive(t *testing.T, a *App, lid string) {
	t.Helper()
	if _, e := a.db.Exec("UPDATE loops SET next_run=? WHERE id=?", now()-1, lid); e != nil {
		t.Fatal(e)
	}
}
func liveRun(t *testing.T, a *App, lid string) Run {
	t.Helper()
	r, e, err := a.claim(lid, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	r = a.finish(r, e)
	if r.Status != "succeeded" || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatal(r)
	}
	return r
}

func TestLiveGrantActivateAdmissionCapAndTakeover(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	sid := newMission(t, a, "Live")
	other := newMission(t, a, "Other")
	ag, token := liveGrant(t, a, sid, 1, 1)
	_, otherToken := liveGrant(t, a, other, 1, 1)
	lid := liveDraft(t, a, token, "create")
	activation(t, a, otherToken, lid, "foreign", 1, 404)
	// Two simultaneous identical activations never reset due time or duplicate.
	var wg sync.WaitGroup
	ids := make(chan string, 2)
	errs := make(chan string, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := agentReq(a, "POST", "/api/agent/loops/"+lid+"/activate", token, activationInput{RequestID: "activate", ExpectedVersion: 1}, "")
			if w.Code != 200 {
				errs <- w.Body.String()
				return
			}
			var p MissionProposal
			json.Unmarshal(w.Body.Bytes(), &p)
			ids <- p.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	var first string
	for x := range ids {
		if first != "" && first != x {
			t.Fatal("activation duplicated")
		}
		first = x
	}
	l, b := readLive(t, a, lid)
	if !l.Enabled || l.Dry || l.Version != 2 || l.Next == nil || b.Status != "active" || b.AuthorizedVersion != 2 || b.AgentID != ag {
		t.Fatal(l, b)
	}
	next := *l.Next
	activation(t, a, token, lid, "activate", 1, 200)
	l, _ = readLive(t, a, lid)
	if *l.Next != next {
		t.Fatal("retry reset cadence")
	}
	activation(t, a, token, lid, "activate", 2, 409)
	mustStatus(t, request(t, a, "POST", "/api/loops/"+lid+"/run", map[string]bool{"dry": false}, true), 403)
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops/"+lid+"/dry-run", token, map[string]any{}, ""), 403)
	in := directInput("live-edit")
	in["action"] = "edit"
	in["loop_id"] = lid
	in["expected_version"] = 2
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, in, ""), 403)
	if _, e := a.loopSave(l, false); !errors.Is(e, errMissionConflict) {
		t.Fatalf("owner changed live binding: %v", e)
	}
	dueLive(t, a, lid)
	r := liveRun(t, a, lid)
	var n int
	a.db.QueryRow("SELECT COUNT(*) FROM mission_live_admissions WHERE agent_id=? AND run_id=?", ag, r.ID).Scan(&n)
	if n != 1 {
		t.Fatal("no admission")
	}
	dueLive(t, a, lid)
	if _, _, e := a.claim(lid, "schedule", false); !errors.Is(e, errMissionForbidden) {
		t.Fatalf("cap: %v", e)
	}
	l, b = readLive(t, a, lid)
	if l.Enabled || !l.Dry || l.Next != nil || b.Status != "held" || b.HeldReason != "rolling 24-hour admission cap reached" {
		t.Fatal(l, b)
	}
	a.db.QueryRow("SELECT COUNT(*) FROM runs WHERE loop_id=?", lid).Scan(&n)
	if n != 1 {
		t.Fatal("unauthorized run")
	}
	activation(t, a, token, lid, "cap-replay", l.Version, 403)
	// Idempotent old receipt never re-enables held loop.
	activation(t, a, token, lid, "activate", 1, 200)
	l, _ = readLive(t, a, lid)
	if l.Enabled {
		t.Fatal("replay enabled held loop")
	}
	mustStatus(t, request(t, a, "POST", "/api/missions/"+sid+"/loops/"+lid+"/takeover", map[string]int{"expected_version": l.Version}, true), 200)
	l, e := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
	if e != nil || l.Enabled || !l.Dry {
		t.Fatal(l, e)
	}
	l.Enabled = true
	l.Dry = false
	if _, e = a.loopSave(l, false); e != nil {
		t.Fatal(e)
	}
	mustStatus(t, request(t, a, "DELETE", "/api/missions/"+sid+"/agents/"+ag, nil, true), 200)
	l, e = scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
	if e != nil || !l.Enabled || l.Dry {
		t.Fatal("owner-managed schedule disrupted", l, e)
	}
}
func TestLiveGrantOneInFlightRevokeAndDurableQuota(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	sid := newMission(t, a, "Two")
	ag, token := liveGrant(t, a, sid, 2, 2)
	first := liveDraft(t, a, token, "first")
	second := liveDraft(t, a, token, "second")
	activation(t, a, token, first, "activate-first", 1, 200)
	activation(t, a, token, second, "activate-second", 1, 200)
	dueLive(t, a, first)
	dueLive(t, a, second)
	r, e, err := a.claim(first, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = a.claim(second, "schedule", false); !errors.Is(err, errBusy) {
		t.Fatalf("one active: %v", err)
	}
	r = a.finish(r, e)
	if r.Status != "succeeded" {
		t.Fatal(r)
	}
	// Owner delete does not reset the rolling admission cap.
	if err = a.remove("loops", first); err != nil {
		t.Fatal(err)
	}
	var n int
	a.db.QueryRow("SELECT COUNT(*) FROM mission_live_admissions WHERE agent_id=?", ag).Scan(&n)
	if n != 1 {
		t.Fatal("quota lost")
	}
	r, e, err = a.claim(second, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	mustStatus(t, request(t, a, "DELETE", "/api/missions/"+sid+"/agents/"+ag, nil, true), 200)
	l, b := readLive(t, a, second)
	if l.Enabled || !l.Dry || b.Status != "held" {
		t.Fatal(l, b)
	}
	// Already admitted work may finish; revocation is not a process cancel.
	r = a.finish(r, e)
	if r.Status != "succeeded" {
		t.Fatal(r)
	}
	a.db.QueryRow("SELECT COUNT(*) FROM mission_live_admissions WHERE agent_id=?", ag).Scan(&n)
	if n != 2 {
		t.Fatal(n)
	}
	activation(t, a, token, second, "revoked-replay", 1, 401)
	if _, _, err = a.claim(second, "schedule", false); err == nil {
		t.Fatal("claim after revoke")
	}
}
func TestLiveGrantExpiryDriftAndCrashRecovery(t *testing.T) {
	a, path, cfg := testApp(t)
	sid := newMission(t, a, "Recovery")
	ag, token := liveGrant(t, a, sid, 2, 3)
	draft := liveDraft(t, a, token, "draft")
	activation(t, a, token, draft, "activate", 1, 200)
	e := cfg.Executors["success"]
	e.Args = []string{"-c", "printf changed"}
	a.cfg.Executors["success"] = e
	dueLive(t, a, draft)
	if _, _, err := a.claim(draft, "schedule", false); !errors.Is(err, errMissionForbidden) {
		t.Fatal(err)
	}
	l, b := readLive(t, a, draft)
	if b.Status != "held" || !l.Dry || l.Enabled {
		t.Fatal(l, b)
	}
	// Restore original config after simulated drift; explicit fresh activation only.
	e.Args = []string{"-c", "printf 'synthetic-success'"}
	a.cfg.Executors["success"] = e
	activation(t, a, token, draft, "reactivate", l.Version, 200)
	// Crash fixture records an admitted running receipt, then reopens without executing.
	l, b = readLive(t, a, draft)
	_, err := a.db.Exec("INSERT INTO runs(id,loop_id,started,source,dry,status,output,version,executor,executor_digest) VALUES('crash-fixture',?,?,'schedule',0,'running','',?, ?, ?)", draft, now(), l.Version, l.Executor, b.ExecutorDigest)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.db.Exec("INSERT INTO mission_live_admissions VALUES('crash-fixture',?,?)", ag, now())
	if err != nil {
		t.Fatal(err)
	}
	a.close()
	a, err = openApp(path, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	l, b = readLive(t, a, draft)
	if l.Enabled || !l.Dry || b.Status != "held" {
		t.Fatal(l, b)
	}
	var status string
	a.db.QueryRow("SELECT status FROM runs WHERE id='crash-fixture'").Scan(&status)
	if status != "interrupted" {
		t.Fatal(status)
	}
	// Uncertain effects must not be admitted again under the old grant.
	activation(t, a, token, draft, "uncertain-retry", l.Version, 409)
	pause := map[string]any{"request_id": "uncertain-pause", "action": "pause", "loop_id": draft, "expected_version": l.Version}
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, pause, ""), 200)
	l, b = readLive(t, a, draft)
	if b.Status != "held" || !b.ReviewRequired {
		t.Fatal("pause erased uncertain hold")
	}
	activation(t, a, token, draft, "uncertain-after-pause", l.Version, 409)

	// No silent reactivation; expired grants hold future eligible loops before due.
	another := liveDraft(t, a, token, "new")
	activation(t, a, token, another, "new-activate", 1, 200)
	a.db.Exec("UPDATE mission_agents SET expires_at=? WHERE id=?", now()-1, ag)
	if err = a.holdExpiredGrants(); err != nil {
		t.Fatal(err)
	}
	l, b = readLive(t, a, another)
	if l.Enabled || !l.Dry || b.Status != "held" {
		t.Fatal(l, b)
	}
	activation(t, a, token, another, "expired", l.Version, 401)
}
func TestDraftOnlyGrantCannotActivate(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	sid := newMission(t, a, "Draft only")
	_, token := agentGrant(t, a, sid, true)
	w := agentReq(a, "POST", "/api/agent/loops", token, directInput("draft"), "")
	mustStatus(t, w, 200)
	lid := decodeProposal(t, w).AppliedLoopID
	activation(t, a, token, lid, "no", 1, 403)
	mustStatus(t, request(t, a, "POST", "/api/loops/"+lid+"/run", map[string]bool{"dry": false}, true), 403)

	w = request(t, a, "POST", "/api/missions/"+sid+"/agents", map[string]any{"name": "invalid", "ttl_minutes": 60, "executors": []string{"success"}, "allow_execute": true, "max_real_runs_per_day": 2}, true)
	mustStatus(t, w, 400)
}

func TestLiveGrantPauseEditReactivateAndExpiryDoesNotCancelOwnerWork(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	sid := newMission(t, a, "Pause")
	_, token := liveGrant(t, a, sid, 1, 5)
	lid := liveDraft(t, a, token, "create")
	activation(t, a, token, lid, "activate", 1, 200)
	pause := map[string]any{"request_id": "pause-live", "action": "pause", "loop_id": lid, "expected_version": 2}
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, pause, ""), 200)
	l, b := readLive(t, a, lid)
	if l.Enabled || !l.Dry || b.Status != "paused" || l.Version != 3 {
		t.Fatal(l, b)
	}
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, pause, ""), 200)
	in := directInput("edit-after-pause")
	in["action"] = "edit"
	in["loop_id"] = lid
	in["expected_version"] = 3
	in["definition"].(map[string]any)["name"] = "Updated draft"
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, in, ""), 200)
	activation(t, a, token, lid, "new-activation", 4, 200)
	l, b = readLive(t, a, lid)
	if !l.Enabled || l.Dry || b.AuthorizedVersion != 5 || l.Name != "Updated draft" {
		t.Fatal(l, b)
	}
	if err := a.remove("loops", lid); err != nil {
		t.Fatal(err)
	}
}

func TestLiveGrantTimeoutRequiresOwnerReviewEvenAfterPause(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	e := a.cfg.Executors["success"]
	e.Args = []string{"-c", "/bin/sleep 2"}
	e.TimeoutSeconds = 1
	a.cfg.Executors["success"] = e
	sid := newMission(t, a, "Timeout")
	_, token := liveGrant(t, a, sid, 1, 5)
	lid := liveDraft(t, a, token, "create")
	activation(t, a, token, lid, "activate", 1, 200)
	dueLive(t, a, lid)
	r, exec, err := a.claim(lid, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	r = a.finish(r, exec)
	if r.Status != "timed-out" {
		t.Fatal(r)
	}
	l, b := readLive(t, a, lid)
	if !b.ReviewRequired || b.Status != "held" || l.Enabled || !l.Dry {
		t.Fatal(l, b)
	}
	activation(t, a, token, lid, "retry", l.Version, 409)
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, map[string]any{"request_id": "pause", "action": "pause", "loop_id": lid, "expected_version": l.Version}, ""), 200)
	l, b = readLive(t, a, lid)
	if !b.ReviewRequired || b.Status != "held" {
		t.Fatal(l, b)
	}
	activation(t, a, token, lid, "retry-after-pause", l.Version, 409)
	mustStatus(t, request(t, a, "POST", "/api/missions/"+sid+"/loops/"+lid+"/takeover", map[string]int{"expected_version": l.Version}, true), 200)
	activation(t, a, token, lid, "retry-after-owner-takeover", l.Version+1, 403)
	r, err = scanRun(a.db.QueryRow("SELECT "+runCols+" FROM runs WHERE id=?", r.ID))
	if err != nil || r.Status != "timed-out" {
		t.Fatal("receipt lost", r, err)
	}
}

func TestLiveGrantNonzeroFailureHoldsWithoutRetryAndLegacyUnchanged(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	e := a.cfg.Executors["success"]
	e.Args = []string{"-c", "printf 'partial fixture effect' > partial-marker; exit 7"}
	a.cfg.Executors["success"] = e
	sid := newMission(t, a, "Failed effect")
	ag, token := liveGrant(t, a, sid, 1, 5)
	lid := liveDraft(t, a, token, "draft")
	activation(t, a, token, lid, "activate", 1, 200)
	dueLive(t, a, lid)
	r, exec, err := a.claim(lid, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	r = a.finish(r, exec)
	if r.Status != "failed" || r.ExitCode == nil || *r.ExitCode != 7 {
		t.Fatal(r)
	}
	l, b := readLive(t, a, lid)
	if l.Enabled || !l.Dry || !b.ReviewRequired || b.Status != "held" {
		t.Fatalf("failed execution did not hold: %+v %+v", l, b)
	}
	activation(t, a, token, lid, "retry", l.Version, 409)
	if _, _, err = a.claim(lid, "schedule", false); err == nil {
		t.Fatal("automatic retry permitted")
	}
	var n int
	a.db.QueryRow("SELECT COUNT(*) FROM mission_live_admissions WHERE agent_id=? AND run_id=?", ag, r.ID).Scan(&n)
	if n != 1 {
		t.Fatal("admission lost")
	}
	mustStatus(t, request(t, a, "POST", "/api/missions/"+sid+"/loops/"+lid+"/takeover", map[string]int{"expected_version": l.Version}, true), 200)
	r, err = scanRun(a.db.QueryRow("SELECT "+runCols+" FROM runs WHERE id=?", r.ID))
	if err != nil || r.Status != "failed" {
		t.Fatal(r, err)
	}
	// Ordinary owner-controlled schedules retain original failure behavior.
	legacy, err := a.loopSave(Loop{SystemID: sid, Name: "Legacy", Trigger: "schedule", Interval: 5, Executor: "success", Enabled: true, Dry: false}, true)
	if err != nil {
		t.Fatal(err)
	}
	dueLive(t, a, legacy)
	r, exec, err = a.claim(legacy, "schedule", false)
	if err != nil {
		t.Fatal(err)
	}
	r = a.finish(r, exec)
	if r.Status != "failed" {
		t.Fatal(r)
	}
	legacyLoop, err := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", legacy))
	if err != nil || !legacyLoop.Enabled || legacyLoop.Next == nil {
		t.Fatal("legacy scheduling changed", legacyLoop, err)
	}
}
