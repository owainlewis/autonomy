package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
)

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	if errors.Is(err, sql.ErrNoRows) {
		code = 404
	}
	if errors.Is(err, errBusy) || errors.Is(err, errMissionConflict) {
		code = 409
	}
	if errors.Is(err, errMissionForbidden) {
		code = 403
	}
	send(w, code, map[string]string{"error": err.Error()})
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("invalid request: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing request data")
	}
	return nil
}

type systemInput struct {
	Name        string `json:"name"`
	Goal        string `json:"goal"`
	Description string `json:"description"`
}
type loopInput struct {
	SystemID   string `json:"system_id"`
	Name       string `json:"name"`
	Trigger    string `json:"trigger"`
	Interval   int    `json:"interval_min"`
	Executor   string `json:"executor"`
	Definition string `json:"definition"`
	Authority  string `json:"authority"`
	Evaluation string `json:"evaluation"`
	Enabled    bool   `json:"enabled"`
	Dry        *bool  `json:"dry"`
}

func (a *App) allowedHost(host string) bool {
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	_, configuredPort, err := net.SplitHostPort(a.address)
	return err == nil && p == configuredPort && (h == "localhost" || net.ParseIP(h) != nil && net.ParseIP(h).IsLoopback())
}
func (a *App) serve(w http.ResponseWriter, r *http.Request) {
	if !a.allowedHost(r.Host) {
		send(w, 403, map[string]string{"error": "host not allowed"})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/agent/") {
		a.agentRoute(w, r)
		return
	}
	if r.Method != "GET" && r.Header.Get("Origin") != "http://"+r.Host {
		send(w, 403, map[string]string{"error": "origin not allowed"})
		return
	}
	if a.authRoute(w, r) {
		return
	}
	if r.Method == "GET" && r.URL.Path == "/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if a.authenticated(r) {
			_, _ = w.Write(ui)
		} else {
			_, _ = w.Write(authUI)
		}
		return
	}
	if !a.authenticated(r) {
		send(w, 401, map[string]string{"error": "authentication required"})
		return
	}
	if r.Method == "GET" && r.URL.Path == "/api/state" {
		s, err := a.state()
		if err != nil {
			send(w, 500, map[string]string{"error": "state unavailable"})
			return
		}
		names := []string{}
		for k := range a.cfg.Executors {
			names = append(names, k)
		}
		sort.Strings(names)
		scripts := []map[string]string{}
		for _, n := range names {
			e := a.cfg.Executors[n]
			scripts = append(scripts, map[string]string{"name": n, "path": e.Path, "prompt_file": e.PromptFile, "prompt_template": e.PromptTemplate, "prompt_sha256": e.PromptSHA, "runtime_input": e.RuntimeInput})
		}
		send(w, 200, map[string]any{"systems": s, "time": now(), "executors": names, "scripts": scripts, "executor": "operator-configured argv"})
		return
	}
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(p) < 2 || p[0] != "api" {
		send(w, 404, map[string]string{"error": "not found"})
		return
	}
	if p[1] == "missions" {
		a.ownerMissionRoute(w, r, p)
		return
	}
	switch {
	case p[1] == "systems" && ((len(p) == 2 && r.Method == "POST") || (len(p) == 3 && r.Method == "PUT")):
		var in systemInput
		if err := decode(w, r, &in); err != nil {
			problem(w, err)
			return
		}
		s := System{Name: in.Name, Goal: in.Goal, Description: in.Description}
		if len(p) == 3 {
			s.ID = p[2]
		}
		k, err := a.systemSave(s, len(p) == 2)
		if err != nil {
			problem(w, err)
			return
		}
		send(w, 200, map[string]string{"id": k})
	case p[1] == "loops" && ((len(p) == 2 && r.Method == "POST") || (len(p) == 3 && r.Method == "PUT")):
		var in loopInput
		if err := decode(w, r, &in); err != nil {
			problem(w, err)
			return
		}
		dry := true
		if in.Dry != nil {
			dry = *in.Dry
		}
		l := Loop{SystemID: in.SystemID, Name: in.Name, Trigger: in.Trigger, Interval: in.Interval, Executor: in.Executor, Definition: in.Definition, Authority: in.Authority, Evaluation: in.Evaluation, Enabled: in.Enabled, Dry: dry}
		if len(p) == 3 {
			l.ID = p[2]
		}
		k, err := a.loopSave(l, len(p) == 2)
		if err != nil {
			problem(w, err)
			return
		}
		send(w, 200, map[string]string{"id": k})
	case len(p) == 3 && (p[1] == "systems" || p[1] == "loops") && r.Method == "DELETE":
		if err := a.remove(p[1], p[2]); err != nil {
			problem(w, err)
			return
		}
		send(w, 200, map[string]string{"id": p[2]})
	case len(p) == 4 && p[1] == "loops" && p[3] == "run" && r.Method == "POST":
		var in struct {
			Dry *bool `json:"dry"`
		}
		if err := decode(w, r, &in); err != nil {
			problem(w, err)
			return
		}
		dry := true
		if in.Dry != nil {
			dry = *in.Dry
		}
		run, e, err := a.claim(p[2], "manual", dry)
		if err != nil {
			problem(w, err)
			return
		}
		// Asynchronous receipt; UI can refresh status and a future MCP adapter can poll.
		go a.finish(run, e)
		send(w, 202, run)
	case len(p) == 3 && p[1] == "runs" && r.Method == "GET":
		v, err := scanRun(a.db.QueryRow("SELECT "+runCols+" FROM runs WHERE id=?", p[2]))
		if err != nil {
			problem(w, err)
			return
		}
		send(w, 200, v)
	default:
		send(w, 404, map[string]string{"error": "not found"})
	}
}
