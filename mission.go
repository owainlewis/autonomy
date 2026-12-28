package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

const missionSchema = `
CREATE TABLE IF NOT EXISTS mission_context(system_id TEXT NOT NULL REFERENCES systems(id) ON DELETE CASCADE,key TEXT NOT NULL,body TEXT NOT NULL,version INTEGER NOT NULL,updated_at INTEGER NOT NULL,PRIMARY KEY(system_id,key));
CREATE TABLE IF NOT EXISTS mission_agents(id TEXT PRIMARY KEY,system_id TEXT NOT NULL REFERENCES systems(id) ON DELETE CASCADE,name TEXT NOT NULL,token_hash TEXT NOT NULL UNIQUE,executors TEXT NOT NULL,executor_digests TEXT NOT NULL,can_manage_draft_loops INTEGER NOT NULL,max_loops INTEGER NOT NULL,min_interval_minutes INTEGER NOT NULL,expires_at INTEGER NOT NULL,revoked_at INTEGER);
CREATE TABLE IF NOT EXISTS mission_proposals(id TEXT PRIMARY KEY,system_id TEXT NOT NULL REFERENCES systems(id) ON DELETE CASCADE,agent_id TEXT NOT NULL REFERENCES mission_agents(id) ON DELETE CASCADE,request_id TEXT NOT NULL,direct INTEGER NOT NULL DEFAULT 0,action TEXT NOT NULL,loop_id TEXT NOT NULL,expected_version INTEGER NOT NULL,definition TEXT NOT NULL,executor_digest TEXT NOT NULL,status TEXT NOT NULL,created_at INTEGER NOT NULL,resolved_at INTEGER,applied_loop_id TEXT NOT NULL DEFAULT '',UNIQUE(agent_id,request_id));
CREATE TABLE IF NOT EXISTS mission_managed_loops(loop_id TEXT PRIMARY KEY REFERENCES loops(id) ON DELETE CASCADE,agent_id TEXT NOT NULL REFERENCES mission_agents(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS mission_dry_runs(run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,agent_id TEXT NOT NULL REFERENCES mission_agents(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS mission_outcomes(run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,loop_id TEXT NOT NULL REFERENCES loops(id) ON DELETE CASCADE,outcome TEXT NOT NULL,evidence TEXT NOT NULL,source_url TEXT NOT NULL,blocker TEXT NOT NULL,next_action TEXT NOT NULL,created_at INTEGER NOT NULL);
`

var contextKey = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$`)
var errMissionConflict = errors.New("mission revision or request conflict")
var errMissionUnauthorized = errors.New("mission agent authentication required")
var errMissionForbidden = errors.New("mission agent authority denied")

type ContextDoc struct {
	Key       string `json:"key"`
	Body      string `json:"body"`
	Version   int    `json:"version"`
	UpdatedAt int64  `json:"updated_at"`
}
type contextInput struct {
	Body            string `json:"body"`
	ExpectedVersion int    `json:"expected_version"`
}
type MissionAgent struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Executors           []string `json:"executors"`
	ExpiresAt           int64    `json:"expires_at"`
	RevokedAt           *int64   `json:"revoked_at"`
	CanManageDraftLoops bool     `json:"can_manage_draft_loops"`
	MaxLoops            int      `json:"max_loops"`
	MinIntervalMinutes  int      `json:"min_interval_minutes"`
	AllowExecute        bool     `json:"allow_execute"`
	MaxRealRunsPerDay   int      `json:"max_real_runs_per_day"`
	executorDigests     map[string]string
}
type agentInput struct {
	Name                string   `json:"name"`
	TTLMinutes          int      `json:"ttl_minutes"`
	Executors           []string `json:"executors"`
	CanManageDraftLoops bool     `json:"can_manage_draft_loops"`
	MaxLoops            int      `json:"max_loops"`
	MinIntervalMinutes  int      `json:"min_interval_minutes"`
	AllowExecute        bool     `json:"allow_execute"`
	MaxRealRunsPerDay   int      `json:"max_real_runs_per_day"`
}
type loopDefinition struct {
	Name       string `json:"name"`
	Trigger    string `json:"trigger"`
	Interval   int    `json:"interval_min"`
	Executor   string `json:"executor"`
	Definition string `json:"definition"`
	Authority  string `json:"authority"`
	Evaluation string `json:"evaluation"`
}
type proposalInput struct {
	RequestID       string          `json:"request_id"`
	Action          string          `json:"action"`
	LoopID          string          `json:"loop_id"`
	ExpectedVersion int             `json:"expected_version"`
	Definition      *loopDefinition `json:"definition"`
}
type MissionProposal struct {
	ID              string          `json:"id"`
	AgentID         string          `json:"agent_id"`
	Direct          bool            `json:"direct"`
	RequestID       string          `json:"request_id"`
	Action          string          `json:"action"`
	LoopID          string          `json:"loop_id"`
	ExpectedVersion int             `json:"expected_version"`
	Definition      *loopDefinition `json:"definition"`
	ExecutorDigest  string          `json:"executor_digest"`
	Status          string          `json:"status"`
	CreatedAt       int64           `json:"created_at"`
	ResolvedAt      *int64          `json:"resolved_at"`
	AppliedLoopID   string          `json:"applied_loop_id"`
}
type Outcome struct {
	RunID          string `json:"run_id"`
	LoopID         string `json:"loop_id"`
	Outcome        string `json:"outcome"`
	Evidence       string `json:"evidence"`
	SourceURL      string `json:"source_url"`
	Blocker        string `json:"blocker"`
	NextAction     string `json:"next_action"`
	VerifiedEffect *int64 `json:"verified_effect"`
	CreatedAt      int64  `json:"created_at"`
}
type MissionView struct {
	SystemID     string            `json:"system_id"`
	Name         string            `json:"name"`
	Goal         string            `json:"goal"`
	Description  string            `json:"description"`
	Loops        []Loop            `json:"loops"`
	Contexts     []ContextDoc      `json:"contexts"`
	Proposals    []MissionProposal `json:"proposals"`
	Outcomes     []Outcome         `json:"outcomes"`
	Agents       []MissionAgent    `json:"agents"`
	LiveBindings []LiveBinding     `json:"live_bindings"`
	Handoffs     []Handoff         `json:"handoffs"`
}

const proposalCols = "id,agent_id,request_id,direct,action,loop_id,expected_version,definition,executor_digest,status,created_at,resolved_at,applied_loop_id"

func missionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errMissionConflict), errors.Is(err, errBusy):
		send(w, 409, map[string]string{"error": err.Error()})
	case errors.Is(err, errMissionUnauthorized):
		send(w, 401, map[string]string{"error": err.Error()})
	case errors.Is(err, errMissionForbidden):
		send(w, 403, map[string]string{"error": err.Error()})
	default:
		problem(w, err)
	}
}
func validText(s string, n int) bool {
	return len(s) <= n && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}
func missionExists(tx *sql.Tx, sid string) error {
	var x string
	return tx.QueryRow("SELECT id FROM systems WHERE id=?", sid).Scan(&x)
}
func scanProposal(row scanner) (MissionProposal, error) {
	var p MissionProposal
	var raw string
	err := row.Scan(&p.ID, &p.AgentID, &p.RequestID, &p.Direct, &p.Action, &p.LoopID, &p.ExpectedVersion, &raw, &p.ExecutorDigest, &p.Status, &p.CreatedAt, &p.ResolvedAt, &p.AppliedLoopID)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &p.Definition)
	}
	return p, err
}
func (a *App) createMissionAgent(sid string, in agentInput) (MissionAgent, string, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.AllowExecute && (!in.CanManageDraftLoops || len(in.Executors) == 0 || in.MaxRealRunsPerDay < 1 || in.MaxRealRunsPerDay > 50) {
		return MissionAgent{}, "", errors.New("execution grant requires draft authority, explicit executor pins and rolling cap 1–50")
	}
	if !in.AllowExecute && in.MaxRealRunsPerDay != 0 {
		return MissionAgent{}, "", errors.New("execution cap requires opt-in")
	}
	if in.Name == "" || !validText(in.Name, 100) || in.TTLMinutes < 1 || in.TTLMinutes > 10080 || len(in.Executors) > 64 {
		return MissionAgent{}, "", errors.New("name, TTL 1–10080 minutes and explicit configured executors required")
	}
	if in.MaxLoops == 0 {
		in.MaxLoops = 10
	}
	if in.MinIntervalMinutes == 0 {
		in.MinIntervalMinutes = 15
	}
	if in.MaxLoops < 1 || in.MaxLoops > 50 || in.MinIntervalMinutes < 5 || in.MinIntervalMinutes > 525600 {
		return MissionAgent{}, "", errors.New("invalid draft loop grant limits")
	}
	var scopes = map[string]string{}
	var seen = map[string]bool{}
	for _, x := range in.Executors {
		if _, ok := a.cfg.Executors[x]; !ok || seen[x] {
			return MissionAgent{}, "", errors.New("invalid or duplicate executor scope")
		}
		seen[x] = true
		scopes[x] = digest(a.cfg.Executors[x])
	}
	if in.Executors == nil {
		in.Executors = []string{}
	}
	raw, _ := json.Marshal(in.Executors)
	digests, _ := json.Marshal(scopes)
	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		return MissionAgent{}, "", err
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes[:])
	ag := MissionAgent{AllowExecute: in.AllowExecute, MaxRealRunsPerDay: in.MaxRealRunsPerDay, ID: id(), Name: in.Name, Executors: in.Executors, CanManageDraftLoops: in.CanManageDraftLoops, MaxLoops: in.MaxLoops, MinIntervalMinutes: in.MinIntervalMinutes, executorDigests: scopes, ExpiresAt: now() + int64(in.TTLMinutes)*60}
	tx, err := a.db.Begin()
	if err != nil {
		return MissionAgent{}, "", err
	}
	defer tx.Rollback()
	if err = missionExists(tx, sid); err != nil {
		return MissionAgent{}, "", err
	}
	var count int
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_agents WHERE system_id=?", sid).Scan(&count); err != nil {
		return MissionAgent{}, "", err
	}
	if count >= 100 {
		return MissionAgent{}, "", errors.New("mission agent limit reached")
	}
	if _, err = tx.Exec("INSERT INTO mission_agents(id,system_id,name,token_hash,executors,executor_digests,can_manage_draft_loops,max_loops,min_interval_minutes,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?)", ag.ID, sid, ag.Name, tokenHash(token), string(raw), string(digests), ag.CanManageDraftLoops, ag.MaxLoops, ag.MinIntervalMinutes, ag.ExpiresAt); err != nil {
		return MissionAgent{}, "", err
	}
	if ag.AllowExecute {
		if _, err = tx.Exec("INSERT INTO mission_execution_grants(agent_id,max_real_runs_per_day) VALUES(?,?)", ag.ID, ag.MaxRealRunsPerDay); err != nil {
			return MissionAgent{}, "", err
		}
	}
	return ag, token, tx.Commit()
}
func agentFromRequest(tx *sql.Tx, r *http.Request) (string, MissionAgent, error) {
	var ag MissionAgent
	var sid, raw, digests string
	if !loopbackClient(r) {
		return "", ag, errMissionUnauthorized
	}
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(t) != 43 {
		return "", ag, errMissionUnauthorized
	}
	err := tx.QueryRow("SELECT system_id,id,name,executors,executor_digests,can_manage_draft_loops,max_loops,min_interval_minutes,expires_at,revoked_at FROM mission_agents WHERE token_hash=? AND expires_at>? AND revoked_at IS NULL", tokenHash(t), now()).Scan(&sid, &ag.ID, &ag.Name, &raw, &digests, &ag.CanManageDraftLoops, &ag.MaxLoops, &ag.MinIntervalMinutes, &ag.ExpiresAt, &ag.RevokedAt)
	if err != nil {
		return "", ag, errMissionUnauthorized
	}
	if json.Unmarshal([]byte(raw), &ag.Executors) != nil || json.Unmarshal([]byte(digests), &ag.executorDigests) != nil {
		return "", ag, errMissionUnauthorized
	}
	if err = getExecutionGrant(tx, &ag); err != nil {
		return "", ag, errMissionUnauthorized
	}
	return sid, ag, nil
}
func writeContext(tx *sql.Tx, sid, key string, in contextInput) (ContextDoc, error) {
	if !contextKey.MatchString(key) || !validText(in.Body, 32768) || in.ExpectedVersion < 0 {
		return ContextDoc{}, errors.New("invalid context key, body or revision")
	}
	if err := missionExists(tx, sid); err != nil {
		return ContextDoc{}, err
	}
	d := ContextDoc{Key: key, Body: in.Body, Version: in.ExpectedVersion + 1, UpdatedAt: now()}
	var r sql.Result
	var err error
	if in.ExpectedVersion == 0 {
		var n int
		if err = tx.QueryRow("SELECT COUNT(*) FROM mission_context WHERE system_id=?", sid).Scan(&n); err != nil {
			return d, err
		}
		if n >= 100 {
			return d, errors.New("context document limit reached")
		}
		r, err = tx.Exec("INSERT OR IGNORE INTO mission_context(system_id,key,body,version,updated_at) VALUES(?,?,?,?,?)", sid, key, d.Body, d.Version, d.UpdatedAt)
	} else {
		r, err = tx.Exec("UPDATE mission_context SET body=?,version=?,updated_at=? WHERE system_id=? AND key=? AND version=?", d.Body, d.Version, d.UpdatedAt, sid, key, in.ExpectedVersion)
	}
	if err != nil {
		return d, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return d, errMissionConflict
	}
	return d, nil
}
func (a *App) missionView(tx *sql.Tx, sid string, owner bool) (MissionView, error) {
	v := MissionView{SystemID: sid, Contexts: []ContextDoc{}, Loops: []Loop{}, Proposals: []MissionProposal{}, Outcomes: []Outcome{}, Agents: []MissionAgent{}}
	if err := tx.QueryRow("SELECT name,goal,description FROM systems WHERE id=?", sid).Scan(&v.Name, &v.Goal, &v.Description); err != nil {
		return v, err
	}
	rows, err := tx.Query("SELECT "+loopCols+" FROM loops WHERE system_id=? ORDER BY rowid", sid)
	if err != nil {
		return v, err
	}
	for rows.Next() {
		l, e := scanLoop(rows)
		if e != nil {
			rows.Close()
			return v, e
		}
		l.Runs = []Run{}
		v.Loops = append(v.Loops, l)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return v, err
	}
	for i := range v.Loops {
		l := &v.Loops[i]
		if e := tx.QueryRow("SELECT agent_id FROM mission_managed_loops WHERE loop_id=?", l.ID).Scan(&l.ManagedAgentID); e != nil && !errors.Is(e, sql.ErrNoRows) {
			return v, e
		}
		rows, err = tx.Query("SELECT id,loop_id,started,finished,source,dry,status,'' AS output,version,executor,executor_digest,exit_code,scheduled_for FROM runs WHERE loop_id=? ORDER BY rowid DESC LIMIT 10", l.ID)
		if err != nil {
			return v, err
		}
		for rows.Next() {
			r, e := scanRun(rows)
			if e != nil {
				rows.Close()
				return v, e
			}
			l.Runs = append(l.Runs, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return v, err
		}
	}
	rows, err = tx.Query("SELECT key,body,version,updated_at FROM mission_context WHERE system_id=? ORDER BY key", sid)
	if err != nil {
		return v, err
	}
	for rows.Next() {
		var c ContextDoc
		if err = rows.Scan(&c.Key, &c.Body, &c.Version, &c.UpdatedAt); err != nil {
			rows.Close()
			return v, err
		}
		v.Contexts = append(v.Contexts, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return v, err
	}
	rows, err = tx.Query("SELECT "+proposalCols+" FROM mission_proposals WHERE system_id=? ORDER BY created_at DESC,id LIMIT 100", sid)
	if err != nil {
		return v, err
	}
	for rows.Next() {
		p, e := scanProposal(rows)
		if e != nil {
			rows.Close()
			return v, e
		}
		v.Proposals = append(v.Proposals, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return v, err
	}
	rows, err = tx.Query("SELECT o.run_id,o.loop_id,o.outcome,o.evidence,o.source_url,o.blocker,o.next_action,o.created_at FROM mission_outcomes o JOIN loops l ON l.id=o.loop_id WHERE l.system_id=? ORDER BY o.created_at DESC,o.run_id LIMIT 100", sid)
	if err != nil {
		return v, err
	}
	for rows.Next() {
		var x Outcome
		if err = rows.Scan(&x.RunID, &x.LoopID, &x.Outcome, &x.Evidence, &x.SourceURL, &x.Blocker, &x.NextAction, &x.CreatedAt); err != nil {
			rows.Close()
			return v, err
		}
		v.Outcomes = append(v.Outcomes, x)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return v, err
	}
	if owner {
		rows, err = tx.Query("SELECT id,name,executors,can_manage_draft_loops,max_loops,min_interval_minutes,expires_at,revoked_at FROM mission_agents WHERE system_id=? ORDER BY expires_at DESC", sid)
		if err != nil {
			return v, err
		}
		for rows.Next() {
			var ag MissionAgent
			var raw string
			if err = rows.Scan(&ag.ID, &ag.Name, &raw, &ag.CanManageDraftLoops, &ag.MaxLoops, &ag.MinIntervalMinutes, &ag.ExpiresAt, &ag.RevokedAt); err != nil {
				rows.Close()
				return v, err
			}
			if err = json.Unmarshal([]byte(raw), &ag.Executors); err != nil {
				rows.Close()
				return v, err
			}
			v.Agents = append(v.Agents, ag)
		}
		err = rows.Err()
		rows.Close()
	}
	if err != nil {
		return v, err
	}
	for i := range v.Agents {
		if err = getExecutionGrant(tx, &v.Agents[i]); err != nil {
			return v, err
		}
	}
	v.LiveBindings, err = bindingsFor(tx, sid)
	if err == nil {
		v.Handoffs, err = handoffsFor(tx, sid)
	}
	return v, err
}
func (d loopDefinition) asLoop(sid string) Loop {
	return Loop{SystemID: sid, Name: d.Name, Trigger: d.Trigger, Interval: d.Interval, Executor: d.Executor, Definition: d.Definition, Authority: d.Authority, Evaluation: d.Evaluation, Dry: true}
}
func (a *App) validateProposal(tx *sql.Tx, sid string, ag MissionAgent, in proposalInput) (string, error) {
	if !contextKey.MatchString(in.RequestID) {
		return "", errors.New("invalid request_id")
	}
	if in.Action != "create" && in.Action != "edit" && in.Action != "pause" {
		return "", errors.New("action must be create, edit or pause")
	}
	if in.Action == "create" {
		if in.LoopID != "" || in.ExpectedVersion != 0 {
			return "", errors.New("create cannot specify loop_id/version")
		}
	} else {
		var v int
		err := tx.QueryRow("SELECT version FROM loops WHERE system_id=? AND id=?", sid, in.LoopID).Scan(&v)
		if err != nil {
			return "", sql.ErrNoRows
		}
		if in.ExpectedVersion != v {
			return "", errMissionConflict
		}
	}
	if in.Action == "pause" {
		if in.Definition != nil {
			return "", errors.New("pause cannot specify a definition")
		}
		return "", nil
	}
	if in.Definition == nil {
		return "", errors.New("definition required")
	}
	l := in.Definition.asLoop(sid)
	if err := a.validateLoop(&l); err != nil {
		return "", err
	}
	for _, v := range []string{l.Name, l.Definition, l.Authority, l.Evaluation} {
		if !validText(v, 4000) {
			return "", errors.New("invalid definition")
		}
	}
	for _, x := range ag.Executors {
		if x == l.Executor {
			fp := digest(a.cfg.Executors[x])
			if ag.executorDigests[x] != fp {
				return "", errMissionConflict
			}
			return fp, nil
		}
	}
	return "", errMissionForbidden
}
func (a *App) propose(tx *sql.Tx, sid string, ag MissionAgent, in proposalInput, direct bool) (MissionProposal, error) {
	var p MissionProposal
	encoded, err := json.Marshal(in.Definition)
	if err != nil {
		return p, err
	}
	p, err = scanProposal(tx.QueryRow("SELECT "+proposalCols+" FROM mission_proposals WHERE agent_id=? AND request_id=?", ag.ID, in.RequestID))
	if err == nil {
		prior, _ := json.Marshal(p.Definition)
		if p.Direct != direct || p.Action != in.Action || p.LoopID != in.LoopID || p.ExpectedVersion != in.ExpectedVersion || string(prior) != string(encoded) {
			return p, errMissionConflict
		}
		return p, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if direct {
		if err = a.checkDirect(tx, sid, ag, in); err != nil {
			return p, err
		}
	}
	fingerprint, err := a.validateProposal(tx, sid, ag, in)
	if err != nil {
		return p, err
	}
	var count int
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_proposals WHERE system_id=? AND status='pending'", sid).Scan(&count); err != nil {
		return p, err
	}
	if count >= 100 {
		return p, errors.New("pending proposal limit reached")
	}
	var total int
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_proposals WHERE agent_id=?", ag.ID).Scan(&total); err != nil {
		return p, err
	}
	if total >= 1000 {
		return p, errors.New("agent proposal history limit reached")
	}
	p = MissionProposal{ID: id(), AgentID: ag.ID, Direct: direct, RequestID: in.RequestID, Action: in.Action, LoopID: in.LoopID, ExpectedVersion: in.ExpectedVersion, Definition: in.Definition, ExecutorDigest: fingerprint, Status: "pending", CreatedAt: now()}
	_, err = tx.Exec("INSERT INTO mission_proposals(id,system_id,agent_id,request_id,direct,action,loop_id,expected_version,definition,executor_digest,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", p.ID, sid, p.AgentID, p.RequestID, p.Direct, p.Action, p.LoopID, p.ExpectedVersion, string(encoded), p.ExecutorDigest, p.Status, p.CreatedAt)
	return p, err
}
func (a *App) resolveProposal(tx *sql.Tx, sid, pid string, apply bool) (MissionProposal, error) {
	p, err := scanProposal(tx.QueryRow("SELECT "+proposalCols+" FROM mission_proposals WHERE system_id=? AND id=?", sid, pid))
	if err != nil {
		return p, err
	}
	want := "rejected"
	if apply {
		want = "applied"
	}
	if p.Status == want {
		return p, nil
	}
	if p.Status != "pending" {
		return p, errMissionConflict
	}
	if apply {
		// A proposal is never approval to run; scope is rechecked at approval time.
		var raw, digests string
		var ag MissionAgent
		if err = tx.QueryRow("SELECT executors,executor_digests FROM mission_agents WHERE system_id=? AND id=? AND revoked_at IS NULL AND expires_at>?", sid, p.AgentID, now()).Scan(&raw, &digests); err != nil {
			return p, errMissionConflict
		}
		if err = json.Unmarshal([]byte(raw), &ag.Executors); err != nil {
			return p, err
		}
		if err = json.Unmarshal([]byte(digests), &ag.executorDigests); err != nil {
			return p, err
		}
		fp, e := a.validateProposal(tx, sid, ag, proposalInput{RequestID: p.RequestID, Action: p.Action, LoopID: p.LoopID, ExpectedVersion: p.ExpectedVersion, Definition: p.Definition})
		if e != nil {
			return p, e
		}
		if fp != p.ExecutorDigest {
			return p, errMissionConflict
		}
		if p.Action == "create" {
			l := p.Definition.asLoop(sid)
			if err = a.validateLoop(&l); err != nil {
				return p, err
			}
			p.AppliedLoopID = id()
			_, err = tx.Exec("INSERT INTO loops(id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation,enabled,dry,next_run) VALUES(?,?,?,?,?,?,?,?,?,0,1,NULL)", p.AppliedLoopID, sid, l.Name, l.Trigger, l.Interval, l.Executor, l.Definition, l.Authority, l.Evaluation)
		} else {
			var res sql.Result
			p.AppliedLoopID = p.LoopID
			if p.Action == "pause" {
				res, err = tx.Exec("UPDATE loops SET enabled=0,dry=1,next_run=NULL,version=version+1 WHERE system_id=? AND id=? AND version=? AND NOT EXISTS(SELECT 1 FROM runs WHERE loop_id=? AND status='running')", sid, p.LoopID, p.ExpectedVersion, p.LoopID)
			} else {
				var active int
				if err = tx.QueryRow("SELECT COUNT(*) FROM mission_live_bindings WHERE loop_id=? AND status='active'", p.LoopID).Scan(&active); err != nil {
					return p, err
				}
				if active != 0 {
					return p, errMissionConflict
				}
				l := p.Definition.asLoop(sid)
				if err = a.validateLoop(&l); err != nil {
					return p, err
				}
				res, err = tx.Exec("UPDATE loops SET name=?,trigger=?,interval_min=?,executor=?,definition=?,authority=?,evaluation=?,enabled=0,dry=1,next_run=NULL,version=version+1 WHERE system_id=? AND id=? AND version=? AND NOT EXISTS(SELECT 1 FROM runs WHERE loop_id=? AND status='running')", l.Name, l.Trigger, l.Interval, l.Executor, l.Definition, l.Authority, l.Evaluation, sid, p.LoopID, p.ExpectedVersion, p.LoopID)
			}
			if err == nil {
				if n, _ := res.RowsAffected(); n != 1 {
					err = errMissionConflict
				} else if p.Action == "pause" {
					_, err = tx.Exec("UPDATE mission_live_bindings SET status='paused',held_reason='explicit pause',updated_at=? WHERE loop_id=? AND NOT EXISTS(SELECT 1 FROM mission_live_uncertainty WHERE loop_id=?)", now(), p.LoopID, p.LoopID)
				}
			}
		}
		if err != nil {
			return p, err
		}
	}
	t := now()
	p.Status = want
	p.ResolvedAt = &t
	_, err = tx.Exec("UPDATE mission_proposals SET status=?,resolved_at=?,applied_loop_id=? WHERE id=?", want, t, p.AppliedLoopID, p.ID)
	return p, err
}

// Parse only an explicit, bounded, single-line script-reported outcome. Never
// treat script output as independently verified evidence, even on exit zero.
const outcomePrefix = "AUTONOMY_OUTCOME_JSON:"

func parseOutcome(r Run) (Outcome, bool) {
	x := Outcome{RunID: r.ID, LoopID: r.LoopID, CreatedAt: now()}
	if r.Dry || r.Status != "succeeded" || r.ExitCode == nil || *r.ExitCode != 0 || strings.Contains(r.Output, "[output truncated]") {
		return x, false
	}
	var payload string
	for _, line := range strings.Split(r.Output, "\n") {
		if s, ok := strings.CutPrefix(line, outcomePrefix); ok {
			if payload != "" || strings.TrimSpace(s) == "" {
				return x, false
			}
			payload = strings.TrimSpace(s)
		}
	}
	if payload == "" || len(payload) > 8192 {
		return x, false
	}
	var in struct {
		Outcome    string `json:"outcome"`
		Evidence   string `json:"evidence"`
		SourceURL  string `json:"source_url"`
		Blocker    string `json:"blocker"`
		NextAction string `json:"next_action"`
	}
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		return x, false
	}
	if dec.More() {
		return x, false
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return x, false
	} else if !errors.Is(err, io.EOF) {
		return x, false
	}
	if in.Outcome == "" || !validText(in.Outcome, 200) || !validText(in.Evidence, 2000) || !validText(in.Blocker, 1000) || !validText(in.NextAction, 1000) || !validText(in.SourceURL, 1000) {
		return x, false
	}
	if in.SourceURL != "" {
		u, e := url.Parse(in.SourceURL)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return x, false
		}
	}
	x.Outcome = in.Outcome
	x.Evidence = in.Evidence
	x.SourceURL = in.SourceURL
	x.Blocker = in.Blocker
	x.NextAction = in.NextAction
	return x, true
}
func recordOutcome(tx *sql.Tx, r Run) error {
	x, ok := parseOutcome(r)
	if !ok {
		return nil
	}
	_, err := tx.Exec("INSERT INTO mission_outcomes(run_id,loop_id,outcome,evidence,source_url,blocker,next_action,created_at) VALUES(?,?,?,?,?,?,?,?)", x.RunID, x.LoopID, x.Outcome, x.Evidence, x.SourceURL, x.Blocker, x.NextAction, x.CreatedAt)
	return err
}

func (a *App) agentRoute(w http.ResponseWriter, r *http.Request) {
	// Bearer API deliberately excludes cookie authority; reject browser cross-origin.
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
		send(w, 403, map[string]string{"error": "origin not allowed"})
		return
	}
	tx, err := a.db.Begin()
	if err != nil {
		missionError(w, err)
		return
	}
	defer tx.Rollback()
	sid, ag, err := agentFromRequest(tx, r)
	if err != nil {
		missionError(w, err)
		return
	}
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	var result any
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/agent/mission":
		result, err = a.missionView(tx, sid, false)
	case r.Method == "PUT" && len(p) == 4 && p[2] == "context":
		var in contextInput
		if err = decode(w, r, &in); err == nil {
			result, err = writeContext(tx, sid, p[3], in)
		}
	case r.Method == "POST" && r.URL.Path == "/api/agent/handoffs":
		var in handoffInput
		if err = decode(w, r, &in); err == nil {
			result, err = createHandoff(tx, sid, ag, in)
		}
	case r.Method == "POST" && len(p) == 5 && p[2] == "handoffs" && p[4] == "claim":
		var in handoffClaimInput
		if err = decode(w, r, &in); err == nil {
			result, err = a.claimHandoff(tx, sid, ag, p[3], in)
		}
	case r.Method == "POST" && len(p) == 5 && p[2] == "handoffs" && p[4] == "resolve":
		var in handoffResolveInput
		if err = decode(w, r, &in); err == nil {
			result, err = resolveHandoff(tx, sid, ag.ID, p[3], false, in)
		}
	case r.Method == "POST" && r.URL.Path == "/api/agent/proposals":
		var in proposalInput
		if err = decode(w, r, &in); err == nil {
			result, err = a.propose(tx, sid, ag, in, false)
		}
	case r.Method == "POST" && r.URL.Path == "/api/agent/loops":
		var in proposalInput
		if err = decode(w, r, &in); err == nil {
			result, err = a.manageDraft(tx, sid, ag, in)
		}
	case r.Method == "POST" && len(p) == 5 && p[2] == "loops" && p[4] == "activate":
		var in activationInput
		if err = decode(w, r, &in); err == nil {
			result, err = a.activateDraft(tx, sid, ag, p[3], in)
		}
	case r.Method == "POST" && len(p) == 5 && p[2] == "loops" && p[4] == "dry-run":
		var in struct{}
		if err = decode(w, r, &in); err == nil {
			result, err = a.agentDryRun(tx, sid, ag, p[3])
		}
	default:
		send(w, 404, map[string]string{"error": "not found"})
		return
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		missionError(w, err)
		return
	}
	send(w, 200, result)
}
func (a *App) ownerMissionRoute(w http.ResponseWriter, r *http.Request, p []string) {
	if len(p) < 3 {
		send(w, 404, map[string]string{"error": "not found"})
		return
	}
	sid := p[2]
	if len(p) == 4 && p[3] == "agents" && r.Method == "POST" {
		var in agentInput
		if err := decode(w, r, &in); err != nil {
			missionError(w, err)
			return
		}
		ag, token, err := a.createMissionAgent(sid, in)
		if err != nil {
			missionError(w, err)
			return
		}
		send(w, 201, map[string]any{"id": ag.ID, "name": ag.Name, "token": token, "expires_at": ag.ExpiresAt, "executors": ag.Executors, "can_manage_draft_loops": ag.CanManageDraftLoops, "max_loops": ag.MaxLoops, "min_interval_minutes": ag.MinIntervalMinutes, "allow_execute": ag.AllowExecute, "max_real_runs_per_day": ag.MaxRealRunsPerDay})
		return
	}
	// Apply shares the same DB transaction and version guard as scheduler claims.
	tx, err := a.db.Begin()
	if err != nil {
		missionError(w, err)
		return
	}
	defer tx.Rollback()
	var result any
	switch {
	case len(p) == 3 && r.Method == "GET":
		result, err = a.missionView(tx, sid, true)
	case len(p) == 5 && p[3] == "context" && r.Method == "PUT":
		var in contextInput
		if err = decode(w, r, &in); err == nil {
			result, err = writeContext(tx, sid, p[4], in)
		}
	case len(p) == 5 && p[3] == "agents" && r.Method == "DELETE":
		var res sql.Result
		res, err = tx.Exec("UPDATE mission_agents SET revoked_at=COALESCE(revoked_at,?) WHERE system_id=? AND id=?", now(), sid, p[4])
		err = affected(res, err)
		if err == nil {
			err = holdLiveGrant(tx, p[4], "agent grant revoked")
		}
		result = map[string]string{"id": p[4]}
	case len(p) == 6 && p[3] == "handoffs" && p[5] == "hold" && r.Method == "POST":
		var in handoffResolveInput
		if err = decode(w, r, &in); err == nil {
			result, err = resolveHandoff(tx, sid, "owner", p[4], true, in)
		}
	case len(p) == 6 && p[3] == "loops" && p[5] == "takeover" && r.Method == "POST":
		var in struct {
			ExpectedVersion int `json:"expected_version"`
		}
		if err = decode(w, r, &in); err == nil {
			result, err = takeoverLiveLoop(tx, sid, p[4], in.ExpectedVersion)
		}
	case len(p) == 6 && p[3] == "proposals" && r.Method == "POST" && (p[5] == "apply" || p[5] == "reject"):
		var in struct{}
		if err = decode(w, r, &in); err == nil {
			result, err = a.resolveProposal(tx, sid, p[4], p[5] == "apply")
		}
	default:
		send(w, 404, map[string]string{"error": "not found"})
		return
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		missionError(w, err)
		return
	}
	send(w, 200, result)
}

// Direct management is granted only for draft loops created by this token.
func (a *App) checkDirect(tx *sql.Tx, sid string, ag MissionAgent, in proposalInput) error {
	if !ag.CanManageDraftLoops {
		return errMissionForbidden
	}
	if in.Definition != nil && in.Definition.Trigger == "schedule" && in.Definition.Interval < ag.MinIntervalMinutes {
		return errMissionForbidden
	}
	if in.Action == "create" {
		var n int
		if err := tx.QueryRow("SELECT COUNT(*) FROM mission_managed_loops m JOIN loops l ON l.id=m.loop_id WHERE m.agent_id=? AND l.system_id=?", ag.ID, sid).Scan(&n); err != nil {
			return err
		}
		if n >= ag.MaxLoops {
			return errMissionForbidden
		}
	} else {
		var exists int
		if err := tx.QueryRow("SELECT COUNT(*) FROM loops WHERE id=? AND system_id=?", in.LoopID, sid).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return sql.ErrNoRows
		}
		var n int
		if err := tx.QueryRow("SELECT COUNT(*) FROM mission_managed_loops m JOIN loops l ON l.id=m.loop_id WHERE m.agent_id=? AND l.system_id=? AND l.id=? AND ((l.enabled=0 AND l.dry=1) OR (?='pause' AND EXISTS(SELECT 1 FROM mission_live_bindings b WHERE b.loop_id=l.id AND b.agent_id=m.agent_id AND b.status='active')))", ag.ID, sid, in.LoopID, in.Action).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return errMissionForbidden
		}
	}
	return nil
}
func (a *App) manageDraft(tx *sql.Tx, sid string, ag MissionAgent, in proposalInput) (MissionProposal, error) {
	p, err := a.propose(tx, sid, ag, in, true)
	if err != nil {
		return p, err
	}
	if p.Status == "applied" {
		return p, nil
	}
	p, err = a.resolveProposal(tx, sid, p.ID, true)
	if err != nil {
		return p, err
	}
	if p.Action == "create" {
		_, err = tx.Exec("INSERT INTO mission_managed_loops(loop_id,agent_id) VALUES(?,?)", p.AppliedLoopID, ag.ID)
	}
	return p, err
}
func (a *App) agentDryRun(tx *sql.Tx, sid string, ag MissionAgent, lid string) (Run, error) {
	var r Run
	if err := a.checkDirect(tx, sid, ag, proposalInput{Action: "pause", LoopID: lid}); err != nil {
		return r, err
	}
	l, err := scanLoop(tx.QueryRow("SELECT "+loopCols+" FROM loops WHERE system_id=? AND id=?", sid, lid))
	if err != nil {
		return r, err
	}
	if l.Enabled || !l.Dry {
		return r, errMissionForbidden
	}
	e, ok := a.cfg.Executors[l.Executor]
	if !ok || ag.executorDigests[l.Executor] != digest(e) {
		return r, errMissionForbidden
	}
	var n int
	if err = tx.QueryRow("SELECT COUNT(*) FROM runs WHERE loop_id=? AND status='running'", lid).Scan(&n); err != nil {
		return r, err
	}
	if n != 0 {
		return r, errBusy
	}
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_dry_runs WHERE agent_id=?", ag.ID).Scan(&n); err != nil {
		return r, err
	}
	if n >= 1000 {
		return r, errors.New("agent dry-run history limit reached")
	}
	t := now()
	r = Run{ID: id(), LoopID: lid, Started: t, Finished: &t, Source: "manual", Dry: true, Status: "dry-run", Output: "Agent draft dry run recorded; no command executed.", Version: l.Version, Executor: l.Executor, ExecutorDigest: digest(e)}
	_, err = tx.Exec("INSERT INTO runs(id,loop_id,started,finished,source,dry,status,output,version,executor,executor_digest,exit_code) VALUES(?,?,?,?,?,?,?,?,?,?,?,NULL)", r.ID, lid, t, t, r.Source, r.Dry, r.Status, r.Output, r.Version, r.Executor, r.ExecutorDigest)
	if err == nil {
		_, err = tx.Exec("INSERT INTO mission_dry_runs(run_id,agent_id) VALUES(?,?)", r.ID, ag.ID)
	}
	return r, err
}
