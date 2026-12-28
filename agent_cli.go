package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

var agentID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$`)

type agentDefinition struct {
	Name       string `json:"name"`
	Trigger    string `json:"trigger"`
	Interval   int    `json:"interval_min"`
	Executor   string `json:"executor"`
	Definition string `json:"definition"`
	Authority  string `json:"authority"`
	Evaluation string `json:"evaluation"`
}
type agentMutation struct {
	RequestID       string           `json:"request_id"`
	ExpectedVersion *int             `json:"expected_version,omitempty"`
	Definition      *agentDefinition `json:"definition,omitempty"`
}

func readAgentCLIInput(in io.Reader, v any) error {
	b, e := io.ReadAll(io.LimitReader(in, 65537))
	if e != nil || len(b) > 65536 {
		return errors.New("agent input too large or unreadable")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid agent JSON input")
	}
	return nil
}

type agentRequest struct {
	method, path, projection, key string
	payload                       any
}

func agentCommand(args []string, in io.Reader) (agentRequest, error) {
	bad := errors.New("usage: autonomy agent mission | status | context list|get KEY|upsert KEY | loop list|create|edit ID|pause ID|activate ID|dry-run ID | proposal list|create|edit ID|pause ID | receipt list | handoff list|create|claim ID|resolve ID")
	get := agentRequest{method: "GET", path: "/api/agent/mission"}
	if len(args) == 1 && (args[0] == "mission" || args[0] == "status") {
		if args[0] == "status" {
			get.projection = "status"
		}
		return get, nil
	}
	if len(args) < 2 || len(args) > 3 {
		return agentRequest{}, bad
	}
	group, action := args[0], args[1]
	key := ""
	if len(args) == 3 {
		key = args[2]
		if !agentID.MatchString(key) {
			return agentRequest{}, errors.New("invalid identifier")
		}
	}
	if action == "list" && key == "" {
		switch group {
		case "context":
			get.projection = "contexts"
		case "loop":
			get.projection = "loops"
		case "proposal":
			get.projection = "proposals"
		case "receipt":
			get.projection = "outcomes"
		case "handoff":
			get.projection = "handoffs"
		default:
			return agentRequest{}, bad
		}
		return get, nil
	}
	if group == "context" && key != "" {
		if action == "get" {
			get.projection = "contexts"
			get.key = key
			return get, nil
		}
		if action == "upsert" {
			var v struct {
				Body            *string `json:"body"`
				ExpectedVersion *int    `json:"expected_version"`
			}
			if e := readAgentCLIInput(in, &v); e != nil {
				return agentRequest{}, e
			}
			if v.Body == nil {
				return agentRequest{}, errors.New("body must be an explicit non-null string")
			}
			if v.ExpectedVersion == nil || *v.ExpectedVersion < 0 {
				return agentRequest{}, errors.New("expected_version is required")
			}
			return agentRequest{method: "PUT", path: "/api/agent/context/" + key, payload: v}, nil
		}
	}
	if group == "loop" && action == "dry-run" && key != "" {
		return agentRequest{method: "POST", path: "/api/agent/loops/" + key + "/dry-run", payload: struct{}{}}, nil
	}
	if group == "loop" && action == "activate" && key != "" {
		var v struct {
			RequestID       string `json:"request_id"`
			ExpectedVersion *int   `json:"expected_version"`
		}
		if e := readAgentCLIInput(in, &v); e != nil {
			return agentRequest{}, e
		}
		if !agentID.MatchString(v.RequestID) {
			return agentRequest{}, errors.New("stable request_id is required")
		}
		if v.ExpectedVersion == nil || *v.ExpectedVersion < 1 {
			return agentRequest{}, errors.New("current positive expected_version is required")
		}
		return agentRequest{method: "POST", path: "/api/agent/loops/" + key + "/activate", payload: v}, nil
	}
	if group == "handoff" {
		switch {
		case action == "create" && key == "":
			var v handoffInput
			if e := readAgentCLIInput(in, &v); e != nil {
				return agentRequest{}, e
			}
			return agentRequest{method: "POST", path: "/api/agent/handoffs", payload: v}, nil
		case action == "claim" && key != "":
			var v handoffClaimInput
			if e := readAgentCLIInput(in, &v); e != nil {
				return agentRequest{}, e
			}
			return agentRequest{method: "POST", path: "/api/agent/handoffs/" + key + "/claim", payload: v}, nil
		case action == "resolve" && key != "":
			var v handoffResolveInput
			if e := readAgentCLIInput(in, &v); e != nil {
				return agentRequest{}, e
			}
			return agentRequest{method: "POST", path: "/api/agent/handoffs/" + key + "/resolve", payload: v}, nil
		default:
			return agentRequest{}, bad
		}
	}
	if group != "loop" && group != "proposal" {
		return agentRequest{}, bad
	}
	if !((action == "create" && key == "") || ((action == "edit" || action == "pause") && key != "")) {
		return agentRequest{}, bad
	}
	var v agentMutation
	if e := readAgentCLIInput(in, &v); e != nil {
		return agentRequest{}, e
	}
	if !agentID.MatchString(v.RequestID) {
		return agentRequest{}, errors.New("stable request_id is required")
	}
	if action == "create" && (v.Definition == nil || v.ExpectedVersion != nil) {
		return agentRequest{}, errors.New("create requires definition and no expected_version")
	}
	if action != "create" && (v.ExpectedVersion == nil || *v.ExpectedVersion < 1) {
		return agentRequest{}, errors.New("current positive expected_version is required")
	}
	if (action == "edit" && v.Definition == nil) || (action == "pause" && v.Definition != nil) {
		return agentRequest{}, errors.New("edit requires definition; pause must omit it")
	}
	p := "/api/agent/loops"
	if group == "proposal" {
		p = "/api/agent/proposals"
	}
	return agentRequest{method: "POST", path: p, payload: struct {
		agentMutation
		Action string `json:"action"`
		LoopID string `json:"loop_id,omitempty"`
	}{v, action, key}}, nil
}
func agentOrigin(raw string) (*url.URL, error) {
	if raw == "" {
		raw = "http://127.0.0.1:8796"
	}
	u, e := url.Parse(raw)
	bad := errors.New("AUTONOMY_URL must be an explicit loopback HTTP IP and port")
	if e != nil || u.Scheme != "http" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, bad
	}
	ip := net.ParseIP(u.Hostname())
	p, e := strconv.ParseUint(u.Port(), 10, 16)
	if ip == nil || !ip.IsLoopback() || e != nil || p == 0 {
		return nil, bad
	}
	return u, nil
}
func agentProject(raw []byte, r agentRequest) ([]byte, error) {
	if r.projection == "" {
		return raw, nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil, errors.New("invalid mission response")
	}
	if r.projection == "status" {
		v := map[string]json.RawMessage{}
		for _, k := range []string{"system_id", "name", "goal", "loops", "proposals", "outcomes"} {
			if x, ok := m[k]; ok {
				v[k] = x
			} else {
				return nil, errors.New("incomplete mission status")
			}
		}
		// Older API-first servers have no recurring-grant bindings. Do not
		// invent an empty state or imply they support schedule activation.
		if bindings, ok := m["live_bindings"]; ok {
			v["live_bindings"] = bindings
		}
		return json.Marshal(v)
	}
	var list []json.RawMessage
	if json.Unmarshal(m[r.projection], &list) != nil {
		return nil, errors.New("invalid mission collection")
	}
	if r.key == "" {
		if list == nil {
			return []byte("[]"), nil
		}
		return m[r.projection], nil
	}
	for _, item := range list {
		var v struct {
			Key string `json:"key"`
		}
		if json.Unmarshal(item, &v) != nil {
			return nil, errors.New("invalid context response")
		}
		if v.Key == r.key {
			return item, nil
		}
	}
	return nil, errors.New("context key not found")
}

// Only named scoped API requests, with one attempt. No cookie, proxy, redirect,
// raw routes, arbitrary shell, manual live run or client-side grant changes.
func runAgentCLI(ctx context.Context, args []string, in io.Reader, out io.Writer, getenv func(string) string) error {
	r, e := agentCommand(args, in)
	if e != nil {
		return e
	}
	u, e := agentOrigin(getenv("AUTONOMY_URL"))
	if e != nil {
		return e
	}
	token := getenv("AUTONOMY_AGENT_TOKEN")
	if len(token) != 43 {
		return errors.New("scoped agent token required")
	}
	decodedToken, tokenErr := base64.RawURLEncoding.Strict().DecodeString(token)
	if tokenErr != nil || len(decodedToken) != 32 || base64.RawURLEncoding.EncodeToString(decodedToken) != token {
		return errors.New("invalid scoped agent token")
	}
	u.Path = r.path
	var body io.Reader
	if r.payload != nil {
		b, e := json.Marshal(r.payload)
		if e != nil || len(b) > 65536 {
			return errors.New("invalid or oversized request")
		}
		body = bytes.NewReader(b)
	}
	req, e := http.NewRequestWithContext(ctx, r.method, u.String(), body)
	if e != nil {
		return errors.New("could not construct agent request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	transport := &http.Transport{DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, ResponseHeaderTimeout: 8 * time.Second, DisableCompression: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return errors.New("agent request failed; inspect mission before retrying mutation")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("agent API HTTP %d; inspect mission before retrying mutation", resp.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if e != nil || len(b) > 4<<20 || !json.Valid(b) {
		return errors.New("invalid or oversized response; inspect mission before retrying")
	}
	result, e := agentProject(b, r)
	if e != nil {
		return e
	}
	// Withhold reflected bearer token rather than printing it.
	var decoded any
	if json.Unmarshal(result, &decoded) != nil {
		return errors.New("invalid response")
	}
	normalized, e := json.Marshal(decoded)
	if e != nil || bytes.Contains(normalized, []byte(token)) || bytes.Contains(b, []byte(token)) {
		return errors.New("credential reflected; output withheld")
	}
	// Preserve JSON numbers without float64 round trips in output.
	var compact bytes.Buffer
	if json.Compact(&compact, result) != nil {
		return errors.New("invalid response")
	}
	compact.WriteByte('\n')
	if _, e = out.Write(compact.Bytes()); e != nil {
		return errors.New("could not write response")
	}
	return nil
}
