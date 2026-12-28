package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

func id() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

const schema = `
PRAGMA foreign_keys=ON;
PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS systems(id TEXT PRIMARY KEY,name TEXT NOT NULL,goal TEXT NOT NULL,description TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS loops(id TEXT PRIMARY KEY,system_id TEXT NOT NULL REFERENCES systems(id) ON DELETE CASCADE,name TEXT NOT NULL,trigger TEXT NOT NULL,interval_min INTEGER NOT NULL,executor TEXT NOT NULL,definition TEXT NOT NULL,authority TEXT NOT NULL,evaluation TEXT NOT NULL,enabled INTEGER NOT NULL DEFAULT 0,dry INTEGER NOT NULL DEFAULT 1,next_run INTEGER,version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS runs(id TEXT PRIMARY KEY,loop_id TEXT NOT NULL REFERENCES loops(id) ON DELETE CASCADE,started INTEGER NOT NULL,finished INTEGER,source TEXT NOT NULL,dry INTEGER NOT NULL,status TEXT NOT NULL,output TEXT NOT NULL,version INTEGER NOT NULL,executor TEXT NOT NULL,executor_digest TEXT NOT NULL,exit_code INTEGER,scheduled_for INTEGER);
CREATE UNIQUE INDEX IF NOT EXISTS one_running_loop ON runs(loop_id) WHERE status='running';
CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY);
`

func (a *App) init() error {
	if _, err := a.db.Exec(schema + authSchema + missionSchema + liveGrantSchema + handoffSchema); err != nil {
		return err
	}
	// Existing schema upgrades in place.
	cols, e := a.db.Query("PRAGMA table_info(runs)")
	if e != nil {
		return e
	}
	hasExit, hasScheduledFor := false, false
	for cols.Next() {
		var cid, notnull, pk int
		var name, typ string
		var def any
		if e = cols.Scan(&cid, &name, &typ, &notnull, &def, &pk); e != nil {
			cols.Close()
			return e
		}
		switch name {
		case "exit_code":
			hasExit = true
		case "scheduled_for":
			hasScheduledFor = true
		}
	}
	e = cols.Err()
	cols.Close()
	if e != nil {
		return e
	}
	if !hasExit {
		if _, e = a.db.Exec("ALTER TABLE runs ADD COLUMN exit_code INTEGER"); e != nil {
			return e
		}
	}
	// Older receipts cannot reconstruct their original due time. Leave it
	// NULL rather than inferring it from the worker's start or next_run.
	if !hasScheduledFor {
		if _, e = a.db.Exec("ALTER TABLE runs ADD COLUMN scheduled_for INTEGER"); e != nil {
			return e
		}
	}
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Interrupted agent-bound runs remain held; no automatic replay.
	if _, err = tx.Exec("INSERT OR IGNORE INTO mission_live_uncertainty(loop_id,detected_at,reason) SELECT b.loop_id,?, 'interrupted run; verify before owner takeover' FROM mission_live_bindings b JOIN runs r ON r.loop_id=b.loop_id WHERE r.status='running'", now()); err != nil {
		return err
	}

	if _, err = tx.Exec("UPDATE mission_live_bindings SET status='held',held_reason='interrupted run; verify before reactivation',updated_at=? WHERE loop_id IN (SELECT loop_id FROM runs WHERE status='running')", now()); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE loops SET dry=1 WHERE id IN (SELECT loop_id FROM mission_live_bindings WHERE status='held')"); err != nil {
		return err
	}
	// A crash leaves an uncertain receipt, never a falsely successful one.
	// Pause affected loops first: an external side effect may already have happened.
	if _, err = tx.Exec("UPDATE loops SET enabled=0,next_run=NULL WHERE EXISTS(SELECT 1 FROM runs WHERE loop_id=loops.id AND status='running')"); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE runs SET status='interrupted',finished=?,output='Service stopped before outcome was recorded; verify before rerun.' WHERE status='running'", now()); err != nil {
		return err
	}
	// Fresh databases start empty; example systems are created deliberately by the operator.

	return tx.Commit()
}

const loopCols = "id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation,enabled,dry,next_run,version"
const runCols = "id,loop_id,started,finished,source,dry,status,output,version,executor,executor_digest,exit_code,scheduled_for"

type scanner interface{ Scan(...any) error }

func scanLoop(s scanner) (Loop, error) {
	var l Loop
	err := s.Scan(&l.ID, &l.SystemID, &l.Name, &l.Trigger, &l.Interval, &l.Executor, &l.Definition, &l.Authority, &l.Evaluation, &l.Enabled, &l.Dry, &l.Next, &l.Version)
	return l, err
}
func scanRun(s scanner) (Run, error) {
	var r Run
	err := s.Scan(&r.ID, &r.LoopID, &r.Started, &r.Finished, &r.Source, &r.Dry, &r.Status, &r.Output, &r.Version, &r.Executor, &r.ExecutorDigest, &r.ExitCode, &r.ScheduledFor)
	return r, err
}
func (a *App) state() ([]System, error) {
	rows, err := a.db.Query("SELECT id,name,goal,description FROM systems ORDER BY rowid")
	if err != nil {
		return nil, err
	}
	all := []System{}
	for rows.Next() {
		var s System
		s.Loops = []Loop{}
		if err = rows.Scan(&s.ID, &s.Name, &s.Goal, &s.Description); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, s)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range all {
		rows, err = a.db.Query("SELECT "+loopCols+" FROM loops WHERE system_id=? ORDER BY rowid", all[i].ID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			l, e := scanLoop(rows)
			if e != nil {
				rows.Close()
				return nil, e
			}
			l.Runs = []Run{}
			all[i].Loops = append(all[i].Loops, l)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		for j := range all[i].Loops {
			l := &all[i].Loops[j]
			rows, err = a.db.Query("SELECT "+runCols+" FROM runs WHERE loop_id=? ORDER BY rowid DESC LIMIT 40", l.ID)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				r, e := scanRun(rows)
				if e != nil {
					rows.Close()
					return nil, e
				}
				l.Runs = append(l.Runs, r)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
		}
	}
	return all, nil
}
func (a *App) validateLoop(l *Loop) error {
	l.Name = strings.TrimSpace(l.Name)
	if l.Name == "" || len(l.Name) > 100 || len(l.Definition) > 4000 || len(l.Authority) > 4000 || len(l.Evaluation) > 4000 || len(l.Executor) > 100 {
		return errors.New("invalid loop fields")
	}
	if l.Trigger != "manual" && l.Trigger != "schedule" {
		return errors.New("trigger must be manual or schedule")
	}
	if l.Trigger == "schedule" && (l.Interval < 1 || l.Interval > 525600) {
		return errors.New("invalid schedule interval")
	}
	if l.Trigger == "manual" {
		l.Interval = 0
	}
	if l.Executor != "" {
		if _, ok := a.cfg.Executors[l.Executor]; !ok {
			return errors.New("executor is not configured by the operator")
		}
	}
	if l.Enabled && l.Trigger == "schedule" && l.Executor == "" && !l.Dry {
		return errors.New("live scheduled run requires configured executor")
	}
	l.Next = nil
	if l.Enabled && l.Trigger == "schedule" {
		t := now() + int64(l.Interval)*60
		l.Next = &t
	}
	return nil
}
func (a *App) systemSave(s System, create bool) (string, error) {
	s.Name = strings.TrimSpace(s.Name)
	s.Goal = strings.TrimSpace(s.Goal)
	if s.Name == "" || len(s.Name) > 100 || s.Goal == "" || len(s.Goal) > 4000 || len(s.Description) > 4000 {
		return "", errors.New("name and goal required")
	}
	if create {
		s.ID = id()
		_, err := a.db.Exec("INSERT INTO systems VALUES(?,?,?,?)", s.ID, s.Name, s.Goal, s.Description)
		return s.ID, err
	}
	res, err := a.db.Exec("UPDATE systems SET name=?,goal=?,description=? WHERE id=?", s.Name, s.Goal, s.Description, s.ID)
	return s.ID, affected(res, err)
}
func affected(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
func (a *App) loopSave(l Loop, create bool) (string, error) {
	if err := a.validateLoop(&l); err != nil {
		return "", err
	}
	if create {
		l.ID = id()
		_, err := a.db.Exec("INSERT INTO loops(id,system_id,name,trigger,interval_min,executor,definition,authority,evaluation,enabled,dry,next_run) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", l.ID, l.SystemID, l.Name, l.Trigger, l.Interval, l.Executor, l.Definition, l.Authority, l.Evaluation, l.Enabled, l.Dry, l.Next)
		return l.ID, err
	}
	tx, err := a.db.Begin()
	if err != nil {
		return l.ID, err
	}
	defer tx.Rollback()
	var bound int
	if err = tx.QueryRow("SELECT COUNT(*) FROM mission_live_bindings WHERE loop_id=?", l.ID).Scan(&bound); err != nil {
		return l.ID, err
	}
	if bound != 0 {
		return l.ID, errMissionConflict
	}
	if l.Enabled && !l.Dry {
		var managed int
		if err = tx.QueryRow("SELECT COUNT(*) FROM mission_managed_loops WHERE loop_id=?", l.ID).Scan(&managed); err != nil {
			return l.ID, err
		}
		if managed != 0 {
			return l.ID, errMissionConflict
		}
	}
	res, err := tx.Exec("UPDATE loops SET name=?,trigger=?,interval_min=?,executor=?,definition=?,authority=?,evaluation=?,enabled=?,dry=?,next_run=?,version=version+1 WHERE id=? AND NOT EXISTS (SELECT 1 FROM runs WHERE loop_id=? AND status='running')", l.Name, l.Trigger, l.Interval, l.Executor, l.Definition, l.Authority, l.Evaluation, l.Enabled, l.Dry, l.Next, l.ID, l.ID)
	if err = affected(res, err); err != nil {
		return l.ID, err
	}
	return l.ID, tx.Commit()
}
func (a *App) remove(kind, key string) error {
	var query string
	switch kind {
	case "systems":
		query = "DELETE FROM systems WHERE id=? AND NOT EXISTS(SELECT 1 FROM loops JOIN runs ON runs.loop_id=loops.id WHERE loops.system_id=? AND runs.status='running')"
	case "loops":
		query = "DELETE FROM loops WHERE id=? AND NOT EXISTS(SELECT 1 FROM runs WHERE loop_id=? AND status='running')"
	default:
		return fmt.Errorf("invalid resource")
	}
	return affected(a.db.Exec(query, key, key))
}
