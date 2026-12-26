package main

import (
	"encoding/json"
	"testing"
)

func TestMissionContextRequiresExplicitBodyAndRevision(t *testing.T) {
	a, _, _ := testApp(t)
	defer a.close()
	sid := newMission(t, a, "Context safety")
	_, token := agentGrant(t, a, sid, true)
	path := "/api/agent/context/notes"
	mustStatus(t, agentReq(a, "PUT", path, token, contextInput{Body: "preserve me", ExpectedVersion: 0}, ""), 200)
	invalid := []string{
		`{"expected_version":1}`, `{"body":null,"expected_version":1}`,
		`{"body":"overwrite","expected_version":null}`, `{"body":"overwrite"}`,
		`{"body":"overwrite","body":"","expected_version":1}`,
		`{"body":"overwrite","expected_version":0,"expected_version":1}`,
	}
	for _, raw := range invalid {
		w := agentReq(a, "PUT", path, token, json.RawMessage(raw), "")
		var body string
		var version int
		a.db.QueryRow("SELECT body,version FROM mission_context WHERE system_id=? AND key='notes'", sid).Scan(&body, &version)
		if w.Code != 400 || body != "preserve me" || version != 1 {
			t.Fatalf("invalid input %s: code=%d body=%q version=%d", raw, w.Code, body, version)
		}
	}
	mustStatus(t, agentReq(a, "PUT", path, token, contextInput{Body: "", ExpectedVersion: 1}, ""), 200)
	var body string
	var version int
	a.db.QueryRow("SELECT body,version FROM mission_context WHERE system_id=? AND key='notes'", sid).Scan(&body, &version)
	if body != "" || version != 2 {
		t.Fatalf("intentional empty not saved: %q %d", body, version)
	}
	// Owner route uses the same strict decoder.
	mustStatus(t, request(t, a, "PUT", "/api/missions/"+sid+"/context/notes", json.RawMessage(`{"expected_version":2}`), true), 400)
}
