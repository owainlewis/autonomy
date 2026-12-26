package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func agentReq(a *App, method, path, token string, payload any, origin string) *httptest.ResponseRecorder {
	var b []byte
	if payload != nil {
		b, _ = json.Marshal(payload)
	}
	r := httptest.NewRequest(method, "http://127.0.0.1:8796"+path, bytes.NewReader(b))
	r.RemoteAddr = "127.0.0.1:12345"
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	return w
}
func mustStatus(t *testing.T, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("want %d got %d: %s", code, w.Code, w.Body.String())
	}
}
func agentGrant(t *testing.T, a *App, sid string, direct bool) (string, string) {
	t.Helper()
	w := request(t, a, "POST", "/api/missions/"+sid+"/agents", map[string]any{"name": "fixture", "ttl_minutes": 30, "executors": []string{"success"}, "can_manage_draft_loops": direct, "max_loops": 1, "min_interval_minutes": 15}, true)
	mustStatus(t, w, 201)
	var x map[string]any
	json.Unmarshal(w.Body.Bytes(), &x)
	return x["id"].(string), x["token"].(string)
}
func newMission(t *testing.T, a *App, name string) string {
	t.Helper()
	sid, e := a.systemSave(System{Name: name, Goal: "A bounded fixture goal"}, true)
	if e != nil {
		t.Fatal(e)
	}
	return sid
}
func directInput(key string) map[string]any {
	return map[string]any{"request_id": key, "action": "create", "definition": map[string]any{"name": "Agent draft", "trigger": "schedule", "interval_min": 15, "executor": "success", "authority": "read only", "evaluation": "fixture"}}
}
func decodeProposal(t *testing.T, w *httptest.ResponseRecorder) MissionProposal {
	t.Helper()
	var p MissionProposal
	if e := json.Unmarshal(w.Body.Bytes(), &p); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestMissionAgentDraftLifecycleAndScope(t *testing.T) {
	a, path, cfg := testApp(t)
	sid := newMission(t, a, "First")
	other := newMission(t, a, "Second")
	foreign, e := a.loopSave(Loop{SystemID: other, Name: "Other private loop", Trigger: "manual", Executor: "success", Dry: true}, true)
	if e != nil {
		t.Fatal(e)
	}
	legacy, e := a.loopSave(Loop{SystemID: sid, Name: "Owner loop", Trigger: "manual", Executor: "success", Dry: true}, true)
	if e != nil {
		t.Fatal(e)
	}
	ag, token := agentGrant(t, a, sid, true)
	var hash string
	if e = a.db.QueryRow("SELECT token_hash FROM mission_agents WHERE id=?", ag).Scan(&hash); e != nil || hash == token || hash != tokenHash(token) {
		t.Fatal("token not hashed")
	}
	mustStatus(t, agentReq(a, "GET", "/api/agent/mission", "", nil, ""), 401)
	mustStatus(t, agentReq(a, "GET", "/api/agent/mission", token, nil, "http://evil.example"), 403)
	mustStatus(t, agentReq(a, "GET", "/api/missions/"+other, token, nil, ""), 401)
	w := agentReq(a, "GET", "/api/agent/mission", token, nil, "")
	mustStatus(t, w, 200)
	if strings.Contains(w.Body.String(), foreign) || strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), ag) {
		t.Fatal("unscoped or token metadata leaked")
	}
	mustStatus(t, agentReq(a, "PUT", "/api/agent/context/notes", token, contextInput{Body: "fixture", ExpectedVersion: 0}, ""), 200)
	mustStatus(t, agentReq(a, "PUT", "/api/agent/context/notes", token, contextInput{Body: "lost write", ExpectedVersion: 0}, ""), 409)
	mustStatus(t, agentReq(a, "PUT", "/api/agent/context/notes", token, contextInput{Body: "fixture v2", ExpectedVersion: 1}, ""), 200)
	// Concurrent identical requests return one durable loop, not two.
	var wg sync.WaitGroup
	results := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- agentReq(a, "POST", "/api/agent/loops", token, directInput("same"), "")
		}()
	}
	wg.Wait()
	close(results)
	var lid string
	for w := range results {
		mustStatus(t, w, 200)
		p := decodeProposal(t, w)
		if p.Status != "applied" || !p.Direct || p.AppliedLoopID == "" {
			t.Fatal(p)
		}
		if lid != "" && lid != p.AppliedLoopID {
			t.Fatal("duplicate")
		}
		lid = p.AppliedLoopID
	}
	l, e := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
	if e != nil || l.Enabled || !l.Dry || l.Next != nil {
		t.Fatal("unsafe loop", l, e)
	}
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, directInput("cap"), ""), 403)
	changed := directInput("same")
	changed["definition"].(map[string]any)["name"] = "different"
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, changed, ""), 409)
	for _, x := range []struct {
		loop string
		code int
	}{{foreign, 404}, {legacy, 403}} {
		mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, map[string]any{"request_id": "pause-" + x.loop, "action": "pause", "loop_id": x.loop, "expected_version": 1}, ""), x.code)
	}
	bad := directInput("fast")
	bad["definition"].(map[string]any)["interval_min"] = 1
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, bad, ""), 403)
	w = agentReq(a, "POST", "/api/agent/loops/"+lid+"/dry-run", token, map[string]any{}, "")
	mustStatus(t, w, 200)
	var r Run
	json.Unmarshal(w.Body.Bytes(), &r)
	if r.Status != "dry-run" || !r.Dry || r.ExitCode != nil {
		t.Fatal(r)
	}
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops/"+foreign+"/dry-run", token, map[string]any{}, ""), 404)
	edit := directInput("edit")
	edit["action"] = "edit"
	edit["loop_id"] = lid
	edit["expected_version"] = 1
	edit["definition"].(map[string]any)["name"] = "Edited"
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, edit, ""), 200)
	pause := map[string]any{"request_id": "pause", "action": "pause", "loop_id": lid, "expected_version": 2}
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, pause, ""), 200)
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, pause, ""), 200)
	a.close()
	a, e = openApp(path, "127.0.0.1:8796", cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer a.close()
	w = agentReq(a, "GET", "/api/agent/mission", token, nil, "")
	mustStatus(t, w, 200)
	var v MissionView
	json.Unmarshal(w.Body.Bytes(), &v)
	if len(v.Contexts) != 1 || v.Contexts[0].Version != 2 || len(v.Loops) != 2 {
		t.Fatal(v)
	}
	mustStatus(t, request(t, a, "DELETE", "/api/missions/"+other+"/agents/"+ag, nil, true), 404)
	mustStatus(t, request(t, a, "DELETE", "/api/missions/"+sid+"/agents/"+ag, nil, true), 200)
	mustStatus(t, agentReq(a, "GET", "/api/agent/mission", token, nil, ""), 401)
}
func TestMissionOwnerProposalAndExpiry(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	sid := newMission(t, a, "Goal")
	ag, token := agentGrant(t, a, sid, false)
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, directInput("no-direct"), ""), 403)
	bad := directInput("wrong-executor")
	bad["definition"].(map[string]any)["executor"] = "failure"
	mustStatus(t, agentReq(a, "POST", "/api/agent/proposals", token, bad, ""), 403)
	bad = directInput("command")
	bad["command"] = "foo"
	mustStatus(t, agentReq(a, "POST", "/api/agent/proposals", token, bad, ""), 400)
	w := agentReq(a, "POST", "/api/agent/proposals", token, directInput("owner-approve"), "")
	mustStatus(t, w, 200)
	p := decodeProposal(t, w)
	if p.Status != "pending" || p.Direct {
		t.Fatal(p)
	}
	url := "/api/missions/" + sid + "/proposals/" + p.ID + "/apply"
	mustStatus(t, agentReq(a, "POST", url, token, map[string]any{}, ""), 403)
	w = request(t, a, "POST", url, map[string]any{}, true)
	mustStatus(t, w, 200)
	p = decodeProposal(t, w)
	if p.Status != "applied" || p.AppliedLoopID == "" {
		t.Fatal(p)
	}
	w = request(t, a, "POST", url, map[string]any{}, true)
	mustStatus(t, w, 200)
	if decodeProposal(t, w).AppliedLoopID != p.AppliedLoopID {
		t.Fatal("owner apply not idempotent")
	}
	w = agentReq(a, "POST", "/api/agent/proposals", token, directInput("expire"), "")
	mustStatus(t, w, 200)
	p = decodeProposal(t, w)
	a.db.Exec("UPDATE mission_agents SET expires_at=0 WHERE id=?", ag)
	mustStatus(t, agentReq(a, "GET", "/api/agent/mission", token, nil, ""), 401)
	mustStatus(t, request(t, a, "POST", "/api/missions/"+sid+"/proposals/"+p.ID+"/apply", map[string]any{}, true), 409)
}
func TestMissionStructuredOutcomeAndUnverifiedEvidence(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	e := a.cfg.Executors["success"]
	e.Args = []string{"-c", `printf '%s\n' 'AUTONOMY_OUTCOME_JSON:{"outcome":"blocked","evidence":"fixture","source_url":"https://example.invalid/issue/1","blocker":"human approval","next_action":"review only"}'`}
	a.cfg.Executors["success"] = e
	lid := addLoop(t, a, "success", "manual", false, false)
	r, e, err := a.claim(lid, "manual", false)
	if err != nil {
		t.Fatal(err)
	}
	r = a.finish(r, e)
	if r.Status != "succeeded" {
		t.Fatal(r)
	}
	var sid string
	a.db.QueryRow("SELECT system_id FROM loops WHERE id=?", lid).Scan(&sid)
	w := request(t, a, "GET", "/api/missions/"+sid, nil, false)
	mustStatus(t, w, 200)
	var v MissionView
	json.Unmarshal(w.Body.Bytes(), &v)
	if len(v.Outcomes) != 1 || v.Outcomes[0].Blocker != "human approval" || v.Outcomes[0].VerifiedEffect != nil || v.Outcomes[0].RunID != r.ID {
		t.Fatal(v)
	}
	x := r
	x.Output = "AUTONOMY_OUTCOME_JSON:{\"outcome\":\"yes\",\"verified_effect\":true}"
	if _, ok := parseOutcome(x); ok {
		t.Fatal("self verification accepted")
	}
	x = r
	x.Output = "AUTONOMY_OUTCOME_JSON:{\"outcome\":\"yes\",\"source_url\":\"javascript:alert(1)\"}"
	if _, ok := parseOutcome(x); ok {
		t.Fatal("unsafe source accepted")
	}
	x = r
	x.Dry = true
	if _, ok := parseOutcome(x); ok {
		t.Fatal("dry result accepted")
	}
	x = r
	x.Output += "AUTONOMY_OUTCOME_JSON:{\"outcome\":\"dup\"}"
	if _, ok := parseOutcome(x); ok {
		t.Fatal("ambiguous result accepted")
	}
}

func TestMissionGrantFingerprintAndOwnerActivation(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	sid := newMission(t, a, "Goal")
	_, token := agentGrant(t, a, sid, true)
	w := agentReq(a, "POST", "/api/agent/loops", token, directInput("create"), "")
	mustStatus(t, w, 200)
	lid := decodeProposal(t, w).AppliedLoopID
	e := a.cfg.Executors["success"]
	old := e
	e.Args = []string{"-c", "echo changed"}
	a.cfg.Executors["success"] = e
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops/"+lid+"/dry-run", token, map[string]any{}, ""), 403)
	in := directInput("changed")
	in["action"] = "edit"
	in["loop_id"] = lid
	in["expected_version"] = 1
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, in, ""), 409)
	a.cfg.Executors["success"] = old
	l, err := scanLoop(a.db.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
	if err != nil {
		t.Fatal(err)
	}
	l.Enabled = true
	l.Dry = false
	if _, err = a.loopSave(l, false); !errors.Is(err, errMissionConflict) {
		t.Fatalf("owner must take over: %v", err)
	}
	mustStatus(t, request(t, a, "POST", "/api/missions/"+sid+"/loops/"+lid+"/takeover", map[string]any{"expected_version": l.Version}, true), 200)
	if _, err = a.loopSave(l, false); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops/"+lid+"/dry-run", token, map[string]any{}, ""), 403)
	in["expected_version"] = 2
	mustStatus(t, agentReq(a, "POST", "/api/agent/loops", token, in, ""), 403)
}
func TestMissionAdditiveMigrationPreservesExistingLoopAndReceipt(t *testing.T) {
	a, path, cfg := testApp(t)
	sid := newMission(t, a, "Legacy")
	lid, err := a.loopSave(Loop{SystemID: sid, Name: "Existing", Trigger: "manual", Executor: "success", Dry: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	r, e, err := a.claim(lid, "manual", true)
	if err != nil {
		t.Fatal(err)
	}
	a.finish(r, e)
	for _, table := range []string{"mission_outcomes", "mission_dry_runs", "mission_managed_loops", "mission_proposals", "mission_agents", "mission_context"} {
		if _, err = a.db.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
	}
	a.close()
	a, err = openApp(path, "127.0.0.1:8796", cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	w := request(t, a, "GET", "/api/missions/"+sid, nil, false)
	mustStatus(t, w, 200)
	var v MissionView
	json.Unmarshal(w.Body.Bytes(), &v)
	if len(v.Loops) != 1 || len(v.Loops[0].Runs) != 1 || v.Loops[0].Runs[0].ID != r.ID || v.Loops[0].Runs[0].Status != "dry-run" || len(v.Contexts) != 0 {
		t.Fatal(v)
	}
}
