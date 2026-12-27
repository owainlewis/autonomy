package main

import (
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
)

func handoffFixture(t *testing.T) (*App, string, Config, string, string, string, string) {
	t.Helper()
	cfg := testConfig(t)
	e := cfg.Executors["success"]
	e.Args = []string{"-c", `printf '%s\n' 'AUTONOMY_OUTCOME_JSON:{"outcome":"created fixture","evidence":"fixture artifact","next_action":"verify handoff once"}'`}
	cfg.Executors["success"] = e
	p := filepath.Join(t.TempDir(), "handoff.db")
	a, err := openApp(p, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	sid := newMission(t, a, "Handoff fixture")
	producer, err := a.loopSave(Loop{SystemID: sid, Name: "Producer", Trigger: "manual", Executor: "success", Dry: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	return a, p, cfg, sid, producer, "success", "failure"
}
func handoffRun(t *testing.T, a *App, lid string, dry bool) Run {
	t.Helper()
	r, e, err := a.claim(lid, "manual", dry)
	if err != nil {
		t.Fatal(err)
	}
	return a.finish(r, e)
}
func handoffOwnerLoop(t *testing.T, a *App, sid, executor string) string {
	t.Helper()
	lid, err := a.loopSave(Loop{SystemID: sid, Name: "Verifier " + executor, Trigger: "manual", Executor: executor, Dry: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	return lid
}
func handoffAgent(t *testing.T, a *App, sid string) (string, string) {
	t.Helper()
	w := request(t, a, "POST", "/api/missions/"+sid+"/agents", map[string]any{"name": "handoff fixture", "ttl_minutes": 60, "executors": []string{"success", "failure"}, "can_manage_draft_loops": false}, true)
	mustStatus(t, w, 201)
	var x map[string]any
	json.Unmarshal(w.Body.Bytes(), &x)
	return x["id"].(string), x["token"].(string)
}
func handoffJSON(t *testing.T, a *App, method, path, token string, body any, status int) map[string]any {
	t.Helper()
	w := agentReq(a, method, path, token, body, "")
	mustStatus(t, w, status)
	var x map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &x); err != nil {
		t.Fatal(err)
	}
	return x
}
func TestHandoffExplicitClaimAndRestart(t *testing.T) {
	a, path, cfg, sid, producer, _, _ := handoffFixture(t)
	defer func() { a.close() }()
	run := handoffRun(t, a, producer, false)
	if run.Status != "succeeded" {
		t.Fatal(run.Status)
	}
	_, token := handoffAgent(t, a, sid)
	// A reported next_action is not an assignment; an authorized planner explicitly creates it.
	view := handoffJSON(t, a, "GET", "/api/agent/mission", token, nil, 200)
	if h, ok := view["handoffs"].([]any); !ok || len(h) != 0 {
		t.Fatalf("missing empty durable handoff list, or implicitly dispatched: %v", view["handoffs"])
	}
	payload := map[string]any{"source_run_id": run.ID, "action_id": "handoff-001", "next_action": "verify fixture", "acceptance": "match artifact bytes"}
	h := handoffJSON(t, a, "POST", "/api/agent/handoffs", token, payload, 200)
	if h["status"] != "pending" {
		t.Fatal(h)
	}
	id := h["id"].(string)
	duplicate := handoffJSON(t, a, "POST", "/api/agent/handoffs", token, payload, 200)
	if duplicate["id"] != id {
		t.Fatal("duplicate creation")
	}
	verifier := handoffOwnerLoop(t, a, sid, "success")
	oldRun := handoffRun(t, a, verifier, false)
	a.close()
	var err error
	a, err = openApp(path, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, other := handoffAgent(t, a, sid)
	claim := map[string]any{"request_id": "claim-001", "expected_version": 1, "loop_id": verifier}
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for _, tok := range []string{token, other} {
		wg.Add(1)
		go func(tok string) {
			defer wg.Done()
			codes <- agentReq(a, "POST", "/api/agent/handoffs/"+id+"/claim", tok, claim, "").Code
		}(tok)
	}
	wg.Wait()
	close(codes)
	counts := map[int]int{}
	for c := range codes {
		counts[c]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatalf("claim race: %v", counts)
	}
	// Winner is identified by replay of same stable request, not by an ambiguous external result.
	var winner string
	for _, tok := range []string{token, other} {
		w := agentReq(a, "POST", "/api/agent/handoffs/"+id+"/claim", tok, claim, "")
		if w.Code == 200 {
			winner = tok
		} else if w.Code != 409 {
			t.Fatal(w.Code)
		}
	}
	if winner == "" {
		t.Fatal("missing winner")
	}
	resolve := map[string]any{"request_id": "resolve-001", "expected_version": 2, "status": "completed", "verification_run_id": oldRun.ID, "evidence": "fixture compared"}
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+id+"/resolve", winner, resolve, 409)
	a.close()
	a, err = openApp(path, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	newRun := handoffRun(t, a, verifier, false)
	resolve["verification_run_id"] = newRun.ID
	done := handoffJSON(t, a, "POST", "/api/agent/handoffs/"+id+"/resolve", winner, resolve, 200)
	if done["status"] != "completed" || done["verification_run_id"] != newRun.ID || done["verified_effect"] != nil {
		t.Fatal(done)
	}
	replay := handoffJSON(t, a, "POST", "/api/agent/handoffs/"+id+"/resolve", winner, resolve, 200)
	if replay["id"] != id {
		t.Fatal("resolution replay changed id")
	}
	claim["request_id"] = "different-claim"
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+id+"/claim", winner, claim, 409)
}

func TestHandoffFailedUnknownAndScopeHold(t *testing.T) {
	a, path, cfg, sid, producer, _, _ := handoffFixture(t)
	defer func() { a.close() }()
	source := handoffRun(t, a, producer, false)
	dry := handoffRun(t, a, producer, true)
	failLoop := handoffOwnerLoop(t, a, sid, "failure")
	failSource := handoffRun(t, a, failLoop, false)
	ag, token := handoffAgent(t, a, sid)
	other := newMission(t, a, "Another mission")
	_, foreign := handoffAgent(t, a, other)
	for _, rid := range []string{dry.ID, failSource.ID} {
		handoffJSON(t, a, "POST", "/api/agent/handoffs", token, map[string]any{"source_run_id": rid, "action_id": "negative", "next_action": "verify", "acceptance": "match"}, 404)
	}
	body := map[string]any{"source_run_id": source.ID, "action_id": "hold-001", "next_action": "check missing artifact", "acceptance": "exact file verified"}
	handoffJSON(t, a, "POST", "/api/agent/handoffs", foreign, body, 404)
	created := handoffJSON(t, a, "POST", "/api/agent/handoffs", token, body, 200)
	hid := created["id"].(string)
	body["acceptance"] = "different acceptance"
	handoffJSON(t, a, "POST", "/api/agent/handoffs", token, body, 409)
	claim := map[string]any{"request_id": "claim-hold", "expected_version": 1, "loop_id": failLoop}
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", foreign, claim, 404)
	_, limited := agentGrant(t, a, sid, false)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", limited, claim, 403)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", token, claim, 200)
	failed := handoffRun(t, a, failLoop, false)
	if failed.Status != "failed" {
		t.Fatal(failed.Status)
	}
	complete := map[string]any{"request_id": "bad-complete", "expected_version": 2, "status": "completed", "verification_run_id": failed.ID, "evidence": "claim success"}
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/resolve", token, complete, 409)
	complete["verification_run_id"] = ""
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/resolve", token, complete, 409)
	// Failure does not auto-requeue; after a restart another identity still cannot claim.
	a.close()
	var err error
	a, err = openApp(path, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, otherToken := handoffAgent(t, a, sid)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", otherToken, claim, 409)
	hold := map[string]any{"request_id": "hold-001", "expected_version": 2, "status": "held", "verification_run_id": failed.ID, "evidence": "failed verification; effects unknown"}
	h := handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/resolve", token, hold, 200)
	if h["status"] != "held" || h["version"] != float64(3) {
		t.Fatal(h)
	}
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/resolve", token, hold, 200)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", otherToken, claim, 409)
	// A separate unresolved claim is held explicitly by the owner after revocation.
	body["action_id"] = "revoke-001"
	body["acceptance"] = "verify"
	h = handoffJSON(t, a, "POST", "/api/agent/handoffs", token, body, 200)
	hid = h["id"].(string)
	claim["request_id"] = "claim-revoke"
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", token, claim, 200)
	mustStatus(t, request(t, a, "DELETE", "/api/missions/"+sid+"/agents/"+ag, nil, true), 200)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", token, claim, 401)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", otherToken, claim, 409)
	hold = map[string]any{"request_id": "owner-hold", "expected_version": 2, "status": "held", "evidence": "claimant revoked; inspect before further work"}
	w := request(t, a, "POST", "/api/missions/"+sid+"/handoffs/"+hid+"/hold", hold, true)
	mustStatus(t, w, 200)
	mustStatus(t, request(t, a, "POST", "/api/missions/"+sid+"/handoffs/"+hid+"/hold", hold, true), 200)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", otherToken, claim, 409)
}

func TestHandoffOneReceiptAndExactLoopVersion(t *testing.T) {
	a, _, _, sid, producer, _, _ := handoffFixture(t)
	defer a.close()
	source := handoffRun(t, a, producer, false)
	_, token := handoffAgent(t, a, sid)
	verifier := handoffOwnerLoop(t, a, sid, "success")
	ids := []string{}
	for _, action := range []string{"one", "two"} {
		body := map[string]any{"source_run_id": source.ID, "action_id": action, "next_action": "verify", "acceptance": "match"}
		h := handoffJSON(t, a, "POST", "/api/agent/handoffs", token, body, 200)
		hid := h["id"].(string)
		ids = append(ids, hid)
		want := 200
		if action == "two" {
			want = 409
		}
		handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", token, map[string]any{"request_id": "claim-" + action, "expected_version": 1, "loop_id": verifier}, want)
	}
	actual := handoffRun(t, a, verifier, false)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+ids[0]+"/resolve", token, map[string]any{"request_id": "resolve", "expected_version": 2, "status": "completed", "verification_run_id": actual.ID, "evidence": "checked"}, 200)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+ids[1]+"/claim", token, map[string]any{"request_id": "claim-two", "expected_version": 1, "loop_id": verifier}, 200)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+ids[1]+"/resolve", token, map[string]any{"request_id": "resolve", "expected_version": 2, "status": "completed", "verification_run_id": actual.ID, "evidence": "reused receipt"}, 409)
	// Another verification on a different revision is not accepted.
	if _, err := a.db.Exec("UPDATE loops SET version=version+1 WHERE id=?", verifier); err != nil {
		t.Fatal(err)
	}
	changed := handoffRun(t, a, verifier, false)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+ids[1]+"/resolve", token, map[string]any{"request_id": "resolve-new", "expected_version": 2, "status": "completed", "verification_run_id": changed.ID, "evidence": "wrong revision"}, 409)
}

func TestHandoffAgentOwnedVerificationRequiresItsAdmission(t *testing.T) {
	a, _, _, sid, producer, _, _ := handoffFixture(t)
	defer a.close()
	source := handoffRun(t, a, producer, false)
	_, token := liveGrant(t, a, sid, 1, 1)
	_, other := liveGrant(t, a, sid, 1, 1)
	lid := liveDraft(t, a, token, "verifier")
	activation(t, a, token, lid, "activate-verifier", 1, 200)
	h := handoffJSON(t, a, "POST", "/api/agent/handoffs", token, map[string]any{"source_run_id": source.ID, "action_id": "managed", "next_action": "verify", "acceptance": "fixture check"}, 200)
	hid := h["id"].(string)
	claim := map[string]any{"request_id": "claim", "expected_version": 1, "loop_id": lid}
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", other, claim, 403)
	handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/claim", token, claim, 200)
	dueLive(t, a, lid)
	actual := liveRun(t, a, lid)
	complete := map[string]any{"request_id": "resolve", "expected_version": 2, "status": "completed", "verification_run_id": actual.ID, "evidence": "scoped verifier fixture checked"}
	result := handoffJSON(t, a, "POST", "/api/agent/handoffs/"+hid+"/resolve", token, complete, 200)
	if result["status"] != "completed" {
		t.Fatal(result)
	}
}
