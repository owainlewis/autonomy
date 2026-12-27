package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const fixtureAgentToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func fixtureAgentEnv(u string) func(string) string {
	return func(k string) string {
		switch k {
		case "AUTONOMY_URL":
			return u
		case "AUTONOMY_AGENT_TOKEN":
			return fixtureAgentToken
		default:
			return ""
		}
	}
}
func TestAgentCLIReadsMission(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/agent/mission" || r.Header.Get("Authorization") != "Bearer "+fixtureAgentToken || r.Header.Get("Cookie") != "" {
			t.Error("wrong scoped request")
		}
		io.WriteString(w, `{"system_id":"s1","name":"Synthetic","goal":"Review","contexts":[{"key":"notes","body":"test","version":3}],"loops":[],"proposals":[],"outcomes":[{"run_id":"r1","verified_effect":null}]}`)
	}))
	defer s.Close()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"mission"}, `"system_id":"s1"`}, {[]string{"status"}, `"outcomes":[`}, {[]string{"context", "list"}, `"key":"notes"`}, {[]string{"context", "get", "notes"}, `"version":3`}, {[]string{"loop", "list"}, `[]`}, {[]string{"proposal", "list"}, `[]`}, {[]string{"receipt", "list"}, `"verified_effect":null`},
	} {
		var out bytes.Buffer
		if e := runAgentCLI(context.Background(), c.args, strings.NewReader(""), &out, fixtureAgentEnv(s.URL)); e != nil || !strings.Contains(out.String(), c.want) {
			t.Fatalf("%v: %v %s", c.args, e, out.String())
		}
	}
}
func TestAgentCLIMutations(t *testing.T) {
	for _, c := range []struct {
		args                []string
		input, method, path string
		expected            map[string]any
	}{
		{[]string{"context", "upsert", "notes"}, `{"body":"draft","expected_version":3}`, "PUT", "/api/agent/context/notes", map[string]any{"body": "draft", "expected_version": float64(3)}},
		{[]string{"loop", "create"}, `{"request_id":"r1","definition":{"name":"Discover","executor":"safe"}}`, "POST", "/api/agent/loops", map[string]any{"action": "create", "request_id": "r1"}},
		{[]string{"proposal", "edit", "l1"}, `{"request_id":"r2","expected_version":4,"definition":{"name":"Discover"}}`, "POST", "/api/agent/proposals", map[string]any{"action": "edit", "loop_id": "l1", "expected_version": float64(4)}},
		{[]string{"loop", "pause", "l1"}, `{"request_id":"r3","expected_version":5}`, "POST", "/api/agent/loops", map[string]any{"action": "pause", "loop_id": "l1", "expected_version": float64(5)}},
		{[]string{"loop", "dry-run", "l1"}, "", "POST", "/api/agent/loops/l1/dry-run", map[string]any{}},
	} {
		t.Run(strings.Join(c.args, "/"), func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != c.path || r.Method != c.method || r.Header.Get("Authorization") != "Bearer "+fixtureAgentToken {
					t.Error("wrong scoped mutation")
				}
				var v map[string]any
				if json.NewDecoder(r.Body).Decode(&v) != nil {
					t.Error("invalid request JSON")
				}
				for k, want := range c.expected {
					if v[k] != want {
						t.Errorf("%s: %v want %v", k, v[k], want)
					}
				}
				if _, ok := v["enabled"]; ok {
					t.Error("live enable leaked")
				}
				io.WriteString(w, `{"id":"fixture"}`)
			}))
			defer s.Close()
			var out bytes.Buffer
			if e := runAgentCLI(context.Background(), c.args, strings.NewReader(c.input), &out, fixtureAgentEnv(s.URL)); e != nil || out.String() != `{"id":"fixture"}`+"\n" {
				t.Fatalf("%v %s", e, out.String())
			}
		})
	}
}
func TestAgentCLIRejectsUnsafeInputs(t *testing.T) {
	for _, c := range []struct {
		args  []string
		input string
	}{
		{[]string{"GET", "/api/state"}, ""}, {[]string{"context", "get", "../private"}, ""}, {[]string{"context", "upsert", "notes"}, `{"body":"x"}`},
		{[]string{"loop", "create"}, `{"request_id":"x","definition":{"enabled":true}}`}, {[]string{"loop", "create"}, `{"request_id":"x","definition":{"argv":["sh"]}}`}, {[]string{"loop", "pause", "l1"}, `{"request_id":"x"}`}, {[]string{"loop", "create"}, `{"request_id":"x","definition":{}}{}`},
	} {
		if _, e := agentCommand(c.args, strings.NewReader(c.input)); e == nil {
			t.Errorf("accepted unsafe input %v", c.args)
		}
	}
	for _, u := range []string{"https://127.0.0.1:8796", "http://127.0.0.1", "http://example.com:8796", "http://localhost:8796", "http://user@127.0.0.1:8796", "http://127.0.0.1:8796/api", "http://127.0.0.1:8796?x=1"} {
		if _, e := agentOrigin(u); e == nil {
			t.Errorf("accepted unsafe origin %s", u)
		}
	}
}
func TestAgentCLINoRetryRedirectOrCredentialLeak(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("redirect followed") }))
	defer target.Close()
	for _, status := range []int{401, 403, 409, 307, 503} {
		count := 0
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count++
			if status == 307 {
				w.Header().Set("Location", target.URL)
			}
			w.WriteHeader(status)
			io.WriteString(w, fixtureAgentToken)
		}))
		var out bytes.Buffer
		e := runAgentCLI(context.Background(), []string{"loop", "pause", "l1"}, strings.NewReader(`{"request_id":"x","expected_version":1}`), &out, fixtureAgentEnv(s.URL))
		s.Close()
		if e == nil || strings.Contains(e.Error(), fixtureAgentToken) || out.Len() != 0 || count != 1 {
			t.Fatal("retry or credential leak")
		}
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"secret":"`+fixtureAgentToken+`"}`) }))
	defer s.Close()
	var out bytes.Buffer
	if e := runAgentCLI(context.Background(), []string{"mission"}, strings.NewReader(""), &out, fixtureAgentEnv(s.URL)); e == nil || out.Len() != 0 {
		t.Fatal("reflected token escaped")
	}
}

func TestAgentCLIRequiresExplicitContextBody(t *testing.T) {
	for _, raw := range []string{`{"expected_version":3}`, `{"body":null,"expected_version":3}`, `{"body":42,"expected_version":3}`} {
		if _, e := agentCommand([]string{"context", "upsert", "notes"}, strings.NewReader(raw)); e == nil {
			t.Fatal("accepted missing/null/non-string body")
		}
	}
	r, e := agentCommand([]string{"context", "upsert", "notes"}, strings.NewReader(`{"body":"","expected_version":3}`))
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(r.payload)
	if e != nil || string(b) != `{"body":"","expected_version":3}` {
		t.Fatalf("explicit empty body changed: %s %v", b, e)
	}
}

func TestAgentCLIRequiresCanonicalTokenAndWithholdsEscapedReflection(t *testing.T) {
	for _, token := range []string{"short", strings.Repeat("A", 42) + "!", strings.Repeat("A", 42) + "B", strings.Repeat("A", 42) + "\n"} {
		var out bytes.Buffer
		env := func(k string) string {
			if k == "AUTONOMY_AGENT_TOKEN" {
				return token
			}
			return ""
		}
		if e := runAgentCLI(context.Background(), []string{"mission"}, strings.NewReader(""), &out, env); e == nil || out.Len() != 0 || strings.Contains(e.Error(), token) {
			t.Fatal("invalid token accepted or reflected")
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"message":"\u0041`+fixtureAgentToken[1:]+`"}`)
	}))
	defer server.Close()
	var out bytes.Buffer
	if e := runAgentCLI(context.Background(), []string{"mission"}, strings.NewReader(""), &out, fixtureAgentEnv(server.URL)); e == nil || out.Len() != 0 {
		t.Fatal("escaped reflected token leaked")
	}
}

func TestAgentCLIScheduledActivationScopedContract(t *testing.T) {
	const input = `{"request_id":"activate-01","expected_version":3}`
	for _, code := range []int{200, 401, 403, 409, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			count := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count++
				if r.Method != "POST" || r.URL.Path != "/api/agent/loops/l1/activate" || r.Header.Get("Authorization") != "Bearer "+fixtureAgentToken || r.Header.Get("Cookie") != "" {
					t.Error("incorrect scoped activation request")
				}
				b, e := io.ReadAll(r.Body)
				if e != nil || string(b) != input {
					t.Errorf("wrong activation JSON: %s", b)
				}
				w.WriteHeader(code)
				if code == 200 {
					io.WriteString(w, `{"action":"activate","direct":true,"status":"applied","applied_loop_id":"l1"}`)
				} else {
					io.WriteString(w, fixtureAgentToken)
				}
			}))
			var out bytes.Buffer
			e := runAgentCLI(context.Background(), []string{"loop", "activate", "l1"}, strings.NewReader(input), &out, fixtureAgentEnv(server.URL))
			server.Close()
			if count != 1 {
				t.Fatal("activation retried")
			}
			if code == 200 {
				if e != nil || !strings.Contains(out.String(), `"applied_loop_id":"l1"`) {
					t.Fatalf("failed applied receipt: %v %s", e, out.String())
				}
			} else if e == nil || out.Len() != 0 || strings.Contains(e.Error(), fixtureAgentToken) {
				t.Fatal("failed activation not held or reflected credential")
			}
		})
	}
	for _, raw := range []string{`{"request_id":"a"}`, `{"request_id":"a","expected_version":0}`, `{"request_id":"a","expected_version":null}`, `{"request_id":"a","expected_version":3,"enabled":true}`, `{"request_id":"a","expected_version":3,"dry":false}`, `{"request_id":"a","expected_version":3,"argv":["sh"]}`} {
		if _, e := agentCommand([]string{"loop", "activate", "l1"}, strings.NewReader(raw)); e == nil {
			t.Fatalf("accepted invalid activation: %s", raw)
		}
	}
	for _, args := range [][]string{{"loop", "run", "l1"}, {"loop", "activate", "../private"}, {"proposal", "activate", "l1"}} {
		if _, e := agentCommand(args, strings.NewReader(input)); e == nil {
			t.Fatalf("accepted unsupported action %v", args)
		}
	}
}

func TestAgentCLIStatusIncludesBindingAndHeldReason(t *testing.T) {
	const fixture = `{"system_id":"s1","name":"Synthetic","goal":"Review","contexts":[],"loops":[{"id":"l1","managed_agent_id":"a1"}],"proposals":[],"outcomes":[],"live_bindings":[{"loop_id":"l1","agent_id":"a1","authorized_version":3,"status":"held","review_required":true,"held_reason":"delivery uncertain"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, fixture) }))
	defer server.Close()
	var out bytes.Buffer
	if e := runAgentCLI(context.Background(), []string{"status"}, strings.NewReader(""), &out, fixtureAgentEnv(server.URL)); e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{`"managed_agent_id":"a1"`, `"live_bindings":[`, `"review_required":true`, `"held_reason":"delivery uncertain"`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %s", want)
		}
	}
}

func TestAgentHandoffRequestsStayScoped(t *testing.T) {
	for _, x := range []struct {
		args       []string
		body, path string
	}{
		{[]string{"handoff", "create"}, `{"source_run_id":"r1","action_id":"a1","next_action":"inspect","acceptance":"check"}`, "/api/agent/handoffs"},
		{[]string{"handoff", "claim", "h1"}, `{"request_id":"claim","expected_version":1,"loop_id":"l1"}`, "/api/agent/handoffs/h1/claim"},
		{[]string{"handoff", "resolve", "h1"}, `{"request_id":"resolve","expected_version":2,"status":"held","evidence":"unknown"}`, "/api/agent/handoffs/h1/resolve"},
	} {
		r, err := agentCommand(x.args, strings.NewReader(x.body))
		if err != nil || r.method != "POST" || r.path != x.path {
			t.Fatalf("%v %v", r, err)
		}
	}
	if _, err := agentCommand([]string{"handoff", "claim", "h1"}, strings.NewReader(`{"command":"arbitrary","request_id":"claim","expected_version":1,"loop_id":"l1"}`)); err == nil {
		t.Fatal("arbitrary field accepted")
	}
	r, err := agentCommand([]string{"handoff", "list"}, strings.NewReader(""))
	if err != nil || r.projection != "handoffs" || r.method != "GET" {
		t.Fatalf("%v %v", r, err)
	}
}
