package main

import (
	"database/sql"
	"errors"
	"strings"
)

// Handoffs are metadata only. They do not enqueue or run a command. Source
// and verification receipt IDs are retained even if an owner deletes a loop.
const handoffSchema = `
CREATE TABLE IF NOT EXISTS mission_handoffs(
 id TEXT PRIMARY KEY,system_id TEXT NOT NULL REFERENCES systems(id) ON DELETE CASCADE,
 source_run_id TEXT NOT NULL,action_id TEXT NOT NULL,next_action TEXT NOT NULL,acceptance TEXT NOT NULL,
 created_by TEXT NOT NULL,created_at INTEGER NOT NULL,status TEXT NOT NULL CHECK(status IN ('pending','claimed','completed','held')),version INTEGER NOT NULL,
 claimed_by TEXT NOT NULL DEFAULT '',claim_request_id TEXT NOT NULL DEFAULT '',claimed_at INTEGER,
 verification_loop_id TEXT NOT NULL DEFAULT '',verification_version INTEGER NOT NULL DEFAULT 0,verification_digest TEXT NOT NULL DEFAULT '',prior_run_rowid INTEGER NOT NULL DEFAULT 0,managed_verifier INTEGER NOT NULL DEFAULT 0,
 verification_run_id TEXT NOT NULL DEFAULT '',resolution_evidence TEXT NOT NULL DEFAULT '',resolved_by TEXT NOT NULL DEFAULT '',resolve_request_id TEXT NOT NULL DEFAULT '',resolved_at INTEGER,
 UNIQUE(system_id,source_run_id,action_id));
CREATE UNIQUE INDEX IF NOT EXISTS one_handoff_completion_receipt ON mission_handoffs(verification_run_id) WHERE status='completed';
CREATE UNIQUE INDEX IF NOT EXISTS one_claim_per_verification_loop ON mission_handoffs(verification_loop_id) WHERE status='claimed';
`

type Handoff struct {
	ID                  string `json:"id"`
	SourceRunID         string `json:"source_run_id"`
	ActionID            string `json:"action_id"`
	NextAction          string `json:"next_action"`
	Acceptance          string `json:"acceptance"`
	CreatedBy           string `json:"created_by"`
	CreatedAt           int64  `json:"created_at"`
	Status              string `json:"status"`
	Version             int    `json:"version"`
	ClaimedBy           string `json:"claimed_by"`
	ClaimRequestID      string `json:"claim_request_id"`
	ClaimedAt           *int64 `json:"claimed_at"`
	VerificationLoopID  string `json:"verification_loop_id"`
	VerificationVersion int    `json:"verification_version"`
	VerificationDigest  string `json:"verification_digest"`
	VerificationRunID   string `json:"verification_run_id"`
	ResolutionEvidence  string `json:"resolution_evidence"`
	ResolvedBy          string `json:"resolved_by"`
	ResolveRequestID    string `json:"resolve_request_id"`
	ResolvedAt          *int64 `json:"resolved_at"`
	// A receipt and reported completion are not independent proof of a business effect.
	VerifiedEffect  *int64 `json:"verified_effect"`
	priorRunRowID   int64
	managedVerifier bool
}

type handoffInput struct {
	SourceRunID string `json:"source_run_id"`
	ActionID    string `json:"action_id"`
	NextAction  string `json:"next_action"`
	Acceptance  string `json:"acceptance"`
}
type handoffClaimInput struct {
	RequestID       string `json:"request_id"`
	ExpectedVersion int    `json:"expected_version"`
	LoopID          string `json:"loop_id"`
}
type handoffResolveInput struct {
	RequestID         string `json:"request_id"`
	ExpectedVersion   int    `json:"expected_version"`
	Status            string `json:"status"`
	VerificationRunID string `json:"verification_run_id"`
	Evidence          string `json:"evidence"`
}

const handoffCols = "id,source_run_id,action_id,next_action,acceptance,created_by,created_at,status,version,claimed_by,claim_request_id,claimed_at,verification_loop_id,verification_version,verification_digest,prior_run_rowid,managed_verifier,verification_run_id,resolution_evidence,resolved_by,resolve_request_id,resolved_at"

func scanHandoff(row scanner) (Handoff, error) {
	var h Handoff
	err := row.Scan(&h.ID, &h.SourceRunID, &h.ActionID, &h.NextAction, &h.Acceptance, &h.CreatedBy, &h.CreatedAt, &h.Status, &h.Version, &h.ClaimedBy, &h.ClaimRequestID, &h.ClaimedAt, &h.VerificationLoopID, &h.VerificationVersion, &h.VerificationDigest, &h.priorRunRowID, &h.managedVerifier, &h.VerificationRunID, &h.ResolutionEvidence, &h.ResolvedBy, &h.ResolveRequestID, &h.ResolvedAt)
	return h, err
}
func readHandoff(tx *sql.Tx, sid, hid string) (Handoff, error) {
	return scanHandoff(tx.QueryRow("SELECT "+handoffCols+" FROM mission_handoffs WHERE system_id=? AND id=?", sid, hid))
}
func handoffsFor(tx *sql.Tx, sid string) ([]Handoff, error) {
	out := []Handoff{}
	rows, err := tx.Query("SELECT "+handoffCols+" FROM mission_handoffs WHERE system_id=? ORDER BY created_at,id", sid)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		h, e := scanHandoff(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
func nonemptyText(s string, max int) bool { return strings.TrimSpace(s) != "" && validText(s, max) }

func createHandoff(tx *sql.Tx, sid string, ag MissionAgent, in handoffInput) (Handoff, error) {
	if !contextKey.MatchString(in.SourceRunID) || !contextKey.MatchString(in.ActionID) || !nonemptyText(in.NextAction, 1000) || !nonemptyText(in.Acceptance, 2000) {
		return Handoff{}, errors.New("source run, stable action ID, next action and acceptance required")
	}
	h, err := scanHandoff(tx.QueryRow("SELECT "+handoffCols+" FROM mission_handoffs WHERE system_id=? AND source_run_id=? AND action_id=?", sid, in.SourceRunID, in.ActionID))
	if err == nil {
		if h.NextAction != in.NextAction || h.Acceptance != in.Acceptance {
			return Handoff{}, errMissionConflict
		}
		return h, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Handoff{}, err
	}
	// A successful actual source receipt with a recorded outcome is required.
	// The outcome's text is never interpreted or automatically dispatched.
	var n int
	if err = tx.QueryRow("SELECT COUNT(*) FROM runs r JOIN loops l ON l.id=r.loop_id JOIN mission_outcomes o ON o.run_id=r.id WHERE l.system_id=? AND r.id=? AND r.status='succeeded' AND r.dry=0 AND r.exit_code=0 AND r.finished IS NOT NULL", sid, in.SourceRunID).Scan(&n); err != nil {
		return Handoff{}, err
	}
	if n != 1 {
		return Handoff{}, sql.ErrNoRows
	}
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_handoffs WHERE system_id=?", sid).Scan(&n); err != nil {
		return Handoff{}, err
	}
	if n >= 200 {
		return Handoff{}, errors.New("mission handoff limit reached")
	}
	h = Handoff{ID: id(), SourceRunID: in.SourceRunID, ActionID: in.ActionID, NextAction: in.NextAction, Acceptance: in.Acceptance, CreatedBy: ag.ID, CreatedAt: now(), Status: "pending", Version: 1}
	_, err = tx.Exec("INSERT INTO mission_handoffs(id,system_id,source_run_id,action_id,next_action,acceptance,created_by,created_at,status,version) VALUES(?,?,?,?,?,?,?,?,?,?)", h.ID, sid, h.SourceRunID, h.ActionID, h.NextAction, h.Acceptance, h.CreatedBy, h.CreatedAt, h.Status, h.Version)
	return h, err
}

func (a *App) claimHandoff(tx *sql.Tx, sid string, ag MissionAgent, hid string, in handoffClaimInput) (Handoff, error) {
	if !contextKey.MatchString(in.RequestID) || in.ExpectedVersion != 1 || !contextKey.MatchString(in.LoopID) {
		return Handoff{}, errors.New("stable request ID, pending version 1 and verification loop required")
	}
	h, err := readHandoff(tx, sid, hid)
	if err != nil {
		return h, err
	}
	if h.ClaimedBy == ag.ID && h.ClaimRequestID == in.RequestID && h.VerificationLoopID == in.LoopID {
		return h, nil
	}
	if h.Status != "pending" || h.Version != in.ExpectedVersion {
		return Handoff{}, errMissionConflict
	}
	l, err := scanLoop(tx.QueryRow("SELECT "+loopCols+" FROM loops WHERE system_id=? AND id=?", sid, in.LoopID))
	if err != nil {
		return Handoff{}, err
	}
	e, ok := a.cfg.Executors[l.Executor]
	if !ok || ag.executorDigests[l.Executor] != digest(e) {
		return Handoff{}, errMissionForbidden
	}
	// A grant may bind an owner-managed verifier or one it already owns,
	// never a different agent's loop. The claim itself grants no execution.
	var managedBy string
	err = tx.QueryRow("SELECT agent_id FROM mission_managed_loops WHERE loop_id=?", l.ID).Scan(&managedBy)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Handoff{}, err
	}
	if managedBy != "" && managedBy != ag.ID {
		return Handoff{}, errMissionForbidden
	}
	var claimed int
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_handoffs WHERE system_id=? AND verification_loop_id=? AND status='claimed'", sid, l.ID).Scan(&claimed); err != nil {
		return Handoff{}, err
	}
	if claimed != 0 {
		return Handoff{}, errMissionConflict
	}
	// Snapshot the already-existing receipts: a claim cannot be completed using
	// a prior successful run (timestamps alone have only second granularity).
	var prior int64
	if err = tx.QueryRow("SELECT COALESCE(MAX(rowid),0) FROM runs WHERE loop_id=?", l.ID).Scan(&prior); err != nil {
		return Handoff{}, err
	}
	res, err := tx.Exec("UPDATE mission_handoffs SET status='claimed',version=version+1,claimed_by=?,claim_request_id=?,claimed_at=?,verification_loop_id=?,verification_version=?,verification_digest=?,prior_run_rowid=?,managed_verifier=? WHERE system_id=? AND id=? AND status='pending' AND version=?", ag.ID, in.RequestID, now(), l.ID, l.Version, digest(e), prior, managedBy != "", sid, hid, in.ExpectedVersion)
	if err != nil {
		return Handoff{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Handoff{}, errMissionConflict
	}
	return readHandoff(tx, sid, hid)
}

func resolveHandoff(tx *sql.Tx, sid, actor, hid string, owner bool, in handoffResolveInput) (Handoff, error) {
	if !contextKey.MatchString(in.RequestID) || in.ExpectedVersion < 1 || !nonemptyText(in.Evidence, 2000) || (in.Status != "completed" && in.Status != "held") {
		return Handoff{}, errors.New("stable request ID, current version, completed or held status, and evidence required")
	}
	if owner && in.Status != "held" {
		return Handoff{}, errMissionForbidden
	}
	h, err := readHandoff(tx, sid, hid)
	if err != nil {
		return h, err
	}
	if !owner && h.ClaimedBy != actor {
		return Handoff{}, errMissionConflict
	}
	if h.ResolvedBy == actor && h.ResolveRequestID == in.RequestID && h.Status == in.Status && h.ResolutionEvidence == in.Evidence && h.VerificationRunID == in.VerificationRunID && in.ExpectedVersion == h.Version-1 {
		return h, nil
	}
	if h.Version != in.ExpectedVersion || !(h.Status == "claimed" || (owner && h.Status == "pending")) {
		return Handoff{}, errMissionConflict
	}
	if in.Status == "completed" && in.VerificationRunID == "" {
		return Handoff{}, errMissionConflict
	}
	if in.VerificationRunID != "" {
		if in.VerificationRunID == h.SourceRunID {
			return Handoff{}, errMissionConflict
		}
		var rowid int64
		var runVersion int
		var runDigest, status string
		var dry bool
		var exitCode, finished *int64
		err = tx.QueryRow("SELECT r.rowid,r.version,r.executor_digest,r.status,r.dry,r.exit_code,r.finished FROM runs r JOIN loops l ON l.id=r.loop_id WHERE l.system_id=? AND l.id=? AND r.id=?", sid, h.VerificationLoopID, in.VerificationRunID).Scan(&rowid, &runVersion, &runDigest, &status, &dry, &exitCode, &finished)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return Handoff{}, errMissionConflict
			}
			return Handoff{}, err
		}
		if rowid <= h.priorRunRowID || runVersion != h.VerificationVersion || runDigest != h.VerificationDigest || dry {
			return Handoff{}, errMissionConflict
		}
		if h.managedVerifier {
			var admitted int
			if err = tx.QueryRow("SELECT COUNT(*) FROM mission_live_admissions WHERE run_id=? AND agent_id=?", in.VerificationRunID, h.ClaimedBy).Scan(&admitted); err != nil {
				return Handoff{}, err
			}
			if admitted != 1 {
				return Handoff{}, errMissionConflict
			}
		}
		if in.Status == "completed" {
			if status != "succeeded" || finished == nil || exitCode == nil || *exitCode != 0 {
				return Handoff{}, errMissionConflict
			}
			var n int
			if err = tx.QueryRow("SELECT COUNT(*) FROM mission_handoffs WHERE verification_run_id=? AND status='completed'", in.VerificationRunID).Scan(&n); err != nil {
				return Handoff{}, err
			}
			if n != 0 {
				return Handoff{}, errMissionConflict
			}
		}
	}
	res, err := tx.Exec("UPDATE mission_handoffs SET status=?,version=version+1,verification_run_id=?,resolution_evidence=?,resolved_by=?,resolve_request_id=?,resolved_at=? WHERE system_id=? AND id=? AND version=?", in.Status, in.VerificationRunID, in.Evidence, actor, in.RequestID, now(), sid, hid, in.ExpectedVersion)
	if err != nil {
		return Handoff{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Handoff{}, errMissionConflict
	}
	return readHandoff(tx, sid, hid)
}
