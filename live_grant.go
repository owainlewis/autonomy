package main

import (
	"database/sql"
	"encoding/json"
	"errors"
)

const liveGrantSchema = `
CREATE TABLE IF NOT EXISTS mission_execution_grants(agent_id TEXT PRIMARY KEY REFERENCES mission_agents(id) ON DELETE CASCADE,max_real_runs_per_day INTEGER NOT NULL CHECK(max_real_runs_per_day BETWEEN 1 AND 50));
CREATE TABLE IF NOT EXISTS mission_live_bindings(loop_id TEXT PRIMARY KEY REFERENCES loops(id) ON DELETE CASCADE,agent_id TEXT NOT NULL REFERENCES mission_agents(id) ON DELETE CASCADE,authorized_version INTEGER NOT NULL,executor_digest TEXT NOT NULL,status TEXT NOT NULL CHECK(status IN ('active','paused','held')),held_reason TEXT NOT NULL DEFAULT '',updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS mission_live_uncertainty(loop_id TEXT PRIMARY KEY REFERENCES loops(id) ON DELETE CASCADE,detected_at INTEGER NOT NULL,reason TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS mission_live_admissions(run_id TEXT PRIMARY KEY,agent_id TEXT NOT NULL REFERENCES mission_agents(id) ON DELETE CASCADE,admitted_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS mission_admission_budget ON mission_live_admissions(agent_id,admitted_at);
`

type LiveBinding struct {
	LoopID            string `json:"loop_id"`
	AgentID           string `json:"agent_id"`
	AuthorizedVersion int    `json:"authorized_version"`
	ExecutorDigest    string `json:"executor_digest"`
	Status            string `json:"status"`
	HeldReason        string `json:"held_reason"`
	UpdatedAt         int64  `json:"updated_at"`
	ReviewRequired    bool   `json:"review_required"`
}
type activationInput struct {
	RequestID       string `json:"request_id"`
	ExpectedVersion int    `json:"expected_version"`
}

const liveBindingCols = "loop_id,agent_id,authorized_version,executor_digest,status,held_reason,updated_at,EXISTS(SELECT 1 FROM mission_live_uncertainty u WHERE u.loop_id=mission_live_bindings.loop_id)"

func bindingFrom(row scanner) (LiveBinding, error) {
	var b LiveBinding
	err := row.Scan(&b.LoopID, &b.AgentID, &b.AuthorizedVersion, &b.ExecutorDigest, &b.Status, &b.HeldReason, &b.UpdatedAt, &b.ReviewRequired)
	return b, err
}
func getExecutionGrant(tx *sql.Tx, ag *MissionAgent) error {
	err := tx.QueryRow("SELECT max_real_runs_per_day FROM mission_execution_grants WHERE agent_id=?", ag.ID).Scan(&ag.MaxRealRunsPerDay)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ag.AllowExecute = true
	return nil
}
func bindingsFor(tx *sql.Tx, sid string) ([]LiveBinding, error) {
	rows, err := tx.Query("SELECT b.loop_id,b.agent_id,b.authorized_version,b.executor_digest,b.status,b.held_reason,b.updated_at,EXISTS(SELECT 1 FROM mission_live_uncertainty u WHERE u.loop_id=b.loop_id) FROM mission_live_bindings b JOIN loops l ON l.id=b.loop_id WHERE l.system_id=? ORDER BY b.updated_at DESC,b.loop_id", sid)
	out := []LiveBinding{}
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		b, e := bindingFrom(rows)
		if e != nil {
			return out, e
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
func (a *App) activateDraft(tx *sql.Tx, sid string, ag MissionAgent, lid string, in activationInput) (MissionProposal, error) {
	var p MissionProposal
	if !contextKey.MatchString(in.RequestID) || in.ExpectedVersion < 1 {
		return p, errors.New("request_id and positive expected_version required")
	}
	if !ag.AllowExecute || !ag.CanManageDraftLoops {
		return p, errMissionForbidden
	}
	p, err := scanProposal(tx.QueryRow("SELECT "+proposalCols+" FROM mission_proposals WHERE agent_id=? AND request_id=?", ag.ID, in.RequestID))
	if err == nil {
		if !p.Direct || p.Action != "activate" || p.LoopID != lid || p.ExpectedVersion != in.ExpectedVersion {
			return p, errMissionConflict
		}
		return p, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if err = a.checkDirect(tx, sid, ag, proposalInput{Action: "edit", LoopID: lid}); err != nil {
		return p, err
	}
	var uncertain int
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_live_uncertainty WHERE loop_id=?", lid).Scan(&uncertain); err != nil {
		return p, err
	}
	if uncertain != 0 {
		return p, errMissionConflict
	}

	l, err := scanLoop(tx.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=? AND system_id=?", lid, sid))
	if err != nil {
		return p, err
	}
	if l.Version != in.ExpectedVersion {
		return p, errMissionConflict
	}
	if l.Trigger != "schedule" || l.Interval < ag.MinIntervalMinutes || l.Enabled || !l.Dry {
		return p, errMissionForbidden
	}
	e, ok := a.cfg.Executors[l.Executor]
	if !ok || ag.executorDigests[l.Executor] != digest(e) {
		return p, errMissionConflict
	}
	if e.PromptFile != "" {
		current := e
		if loadPrompt(&current) != nil || current.PromptSHA != e.PromptSHA {
			return p, errMissionConflict
		}
	}
	var n int
	if err = tx.QueryRow("SELECT COUNT(*) FROM runs WHERE loop_id=? AND status='running'", lid).Scan(&n); err != nil {
		return p, err
	}
	if n != 0 {
		return p, errBusy
	}
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_live_admissions WHERE agent_id=? AND admitted_at>?", ag.ID, now()-86400).Scan(&n); err != nil {
		return p, err
	}
	if n >= ag.MaxRealRunsPerDay {
		return p, errMissionForbidden
	}
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_proposals WHERE agent_id=?", ag.ID).Scan(&n); err != nil {
		return p, err
	}
	if n >= 1000 {
		return p, errors.New("agent proposal history limit reached")
	}
	t := now()
	next := t + int64(l.Interval)*60
	res, err := tx.Exec("UPDATE loops SET enabled=1,dry=0,next_run=?,version=version+1 WHERE id=? AND system_id=? AND version=? AND enabled=0 AND dry=1", next, lid, sid, l.Version)
	if err = affected(res, err); err != nil {
		return p, errMissionConflict
	}
	fp := digest(e)
	// Existing held/paused same-agent binding can be explicitly reactivated;
	// a different grant cannot inherit the old live authority.
	var oldAgent string
	err = tx.QueryRow("SELECT agent_id FROM mission_live_bindings WHERE loop_id=?", lid).Scan(&oldAgent)
	if err == nil && oldAgent != ag.ID {
		return p, errMissionForbidden
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if _, err = tx.Exec("INSERT INTO mission_live_bindings(loop_id,agent_id,authorized_version,executor_digest,status,held_reason,updated_at) VALUES(?,?,?,?,'active','',?) ON CONFLICT(loop_id) DO UPDATE SET authorized_version=excluded.authorized_version,executor_digest=excluded.executor_digest,status='active',held_reason='',updated_at=excluded.updated_at", lid, ag.ID, l.Version+1, fp, t); err != nil {
		return p, err
	}
	p = MissionProposal{ID: id(), AgentID: ag.ID, Direct: true, RequestID: in.RequestID, Action: "activate", LoopID: lid, ExpectedVersion: in.ExpectedVersion, ExecutorDigest: fp, Status: "applied", CreatedAt: t, ResolvedAt: &t, AppliedLoopID: lid}
	_, err = tx.Exec("INSERT INTO mission_proposals(id,system_id,agent_id,request_id,direct,action,loop_id,expected_version,definition,executor_digest,status,created_at,resolved_at,applied_loop_id) VALUES(?,?,?,?,1,'activate',?,?, 'null',?, 'applied',?,?,?)", p.ID, sid, ag.ID, in.RequestID, lid, in.ExpectedVersion, fp, t, t, lid)
	return p, err
}

// Check an agent-bound admission under the same transaction as the existing
// scheduler claim. Never reinterpret a missing/revoked grant as owner authority.
func (a *App) liveAdmission(tx *sql.Tx, l Loop, source string, dry bool, e Executor, exists, promptDrift bool) (string, string, error) {
	// Owner Run Now may not implicitly take ownership of an agent draft.
	if source != "schedule" && !dry {
		var managed int
		if err := tx.QueryRow("SELECT COUNT(*) FROM mission_managed_loops WHERE loop_id=?", l.ID).Scan(&managed); err != nil {
			return "", "", err
		}
		if managed != 0 {
			return "", "", errMissionForbidden
		}
	}
	b, err := bindingFrom(tx.QueryRow("SELECT "+liveBindingCols+" FROM mission_live_bindings WHERE loop_id=?", l.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if source != "schedule" {
		if dry {
			return "", "", nil
		}
		return "", "", errMissionForbidden
	}
	if b.ReviewRequired || b.Status != "active" || b.AuthorizedVersion != l.Version || !l.Enabled || l.Dry || l.Trigger != "schedule" {
		return "", "agent binding no longer matches active loop revision", nil
	}
	var sid, raw string
	var exp int64
	var revoked *int64
	var can bool
	var min, max, cap int
	err = tx.QueryRow("SELECT a.system_id,a.executor_digests,a.expires_at,a.revoked_at,a.can_manage_draft_loops,a.min_interval_minutes,a.max_loops,g.max_real_runs_per_day FROM mission_agents a JOIN mission_execution_grants g ON g.agent_id=a.id JOIN mission_managed_loops m ON m.agent_id=a.id AND m.loop_id=? WHERE a.id=?", l.ID, b.AgentID).Scan(&sid, &raw, &exp, &revoked, &can, &min, &max, &cap)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "agent execution grant or ownership missing", nil
	}
	if err != nil {
		return "", "", err
	}
	if sid != l.SystemID || revoked != nil || exp <= now() || !can || l.Interval < min || cap < 1 || cap > 50 {
		return "", "agent grant expired, revoked or no longer covers loop", nil
	}
	var pins map[string]string
	if err = json.Unmarshal([]byte(raw), &pins); err != nil {
		return "", "agent grant fingerprint invalid", nil
	}
	if !exists || promptDrift || b.ExecutorDigest != digest(e) || pins[l.Executor] != b.ExecutorDigest {
		return "", "configured executor or prompt differs from approved grant", nil
	}
	var n int
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_managed_loops m JOIN loops x ON x.id=m.loop_id WHERE m.agent_id=? AND x.system_id=?", b.AgentID, sid).Scan(&n); err != nil {
		return "", "", err
	}
	if n > max {
		return "", "agent loop count exceeds grant", nil
	}
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_live_admissions WHERE agent_id=? AND admitted_at>?", b.AgentID, now()-86400).Scan(&n); err != nil {
		return "", "", err
	}
	if n >= cap {
		return "", "rolling 24-hour admission cap reached", nil
	}
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_live_admissions a JOIN runs r ON r.id=a.run_id WHERE a.agent_id=? AND r.status='running'", b.AgentID).Scan(&n); err != nil {
		return "", "", err
	}
	if n > 0 {
		return "", "", errBusy
	}
	return b.AgentID, "", nil
}
func holdLiveLoop(tx *sql.Tx, lid, reason string) error {
	if _, err := tx.Exec("UPDATE loops SET enabled=0,dry=1,next_run=NULL,version=version+1 WHERE id=? AND enabled=1", lid); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE mission_live_bindings SET status='held',held_reason=?,updated_at=? WHERE loop_id=? AND NOT EXISTS(SELECT 1 FROM mission_live_uncertainty WHERE loop_id=?)", reason, now(), lid, lid)
	return err
}
func holdLiveGrant(tx *sql.Tx, aid, reason string) error {
	if _, err := tx.Exec("UPDATE loops SET enabled=0,dry=1,next_run=NULL,version=version+1 WHERE enabled=1 AND id IN(SELECT loop_id FROM mission_live_bindings WHERE agent_id=? AND status='active')", aid); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE mission_live_bindings SET status='held',held_reason=?,updated_at=? WHERE agent_id=? AND status='active'", reason, now(), aid)
	return err
}
func (a *App) holdExpiredGrants() error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT DISTINCT b.agent_id FROM mission_live_bindings b LEFT JOIN mission_agents a ON a.id=b.agent_id WHERE b.status='active' AND (a.id IS NULL OR a.revoked_at IS NOT NULL OR a.expires_at<=?)", now())
	if err != nil {
		return err
	}
	ids := []string{}
	for rows.Next() {
		var v string
		if err = rows.Scan(&v); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, aid := range ids {
		if err = holdLiveGrant(tx, aid, "agent grant expired or revoked"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func takeoverLiveLoop(tx *sql.Tx, sid, lid string, expected int) (any, error) {
	if expected < 1 {
		return nil, errors.New("positive expected_version required")
	}
	var agent string
	err := tx.QueryRow("SELECT m.agent_id FROM mission_managed_loops m JOIN loops l ON l.id=m.loop_id WHERE l.id=? AND l.system_id=?", lid, sid).Scan(&agent)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec("UPDATE loops SET enabled=0,dry=1,next_run=NULL,version=version+1 WHERE id=? AND system_id=? AND version=? AND NOT EXISTS(SELECT 1 FROM runs WHERE loop_id=? AND status='running')", lid, sid, expected, lid)
	if err = affected(res, err); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errMissionConflict
		}
		return nil, err
	}
	if _, err = tx.Exec("DELETE FROM mission_live_uncertainty WHERE loop_id=?", lid); err != nil {
		return nil, err
	}
	if _, err = tx.Exec("DELETE FROM mission_live_bindings WHERE loop_id=?", lid); err != nil {
		return nil, err
	}
	if _, err = tx.Exec("DELETE FROM mission_managed_loops WHERE loop_id=?", lid); err != nil {
		return nil, err
	}
	return map[string]any{"id": lid, "version": expected + 1, "enabled": false, "dry": true}, nil
}
