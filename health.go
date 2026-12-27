package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The watchdog reads receipts, not their output, and never opens App or runs a
// scheduler. A successful command is not an independently verified effect.
type healthReceipt struct {
	ID           string `json:"id"`
	Started      int64  `json:"started"`
	Finished     *int64 `json:"finished"`
	Source       string `json:"source"`
	Status       string `json:"status"`
	Version      int    `json:"version"`
	Dry          bool   `json:"dry"`
	ScheduledFor *int64 `json:"scheduled_for"`
}

type healthAlert struct {
	Key    string `json:"key"`
	Level  string `json:"level"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type healthLoop struct {
	ID                           string         `json:"id"`
	Name                         string         `json:"name"`
	Trigger                      string         `json:"trigger"`
	IntervalMinutes              int            `json:"interval_minutes"`
	Enabled                      bool           `json:"enabled"`
	Dry                          bool           `json:"dry"`
	Version                      int            `json:"version"`
	NextExpected                 *int64         `json:"next_expected"`
	LastAttempt                  *healthReceipt `json:"last_attempt"`
	LastScheduled                *healthReceipt `json:"last_scheduled"`
	UnrecoveredOverdue           *healthReceipt `json:"unrecovered_overdue"`
	LastExecutionSuccess         *healthReceipt `json:"last_execution_success"`
	LastVerifiedEffect           *int64         `json:"last_verified_effect"`
	ConsecutiveFailures          int            `json:"consecutive_failures"`
	ConsecutiveScheduledFailures int            `json:"consecutive_scheduled_failures"`
	State                        string         `json:"state"`
	Alerts                       []healthAlert  `json:"alerts"`
}

type healthReport struct {
	CheckedAt int64        `json:"checked_at"`
	Status    string       `json:"status"`
	Error     string       `json:"error,omitempty"`
	Loops     []healthLoop `json:"loops"`
}

func (r healthReport) exitCode() int {
	switch r.Status {
	case "no-alerts":
		return 0
	case "attention":
		return 1
	default:
		return 2
	}
}

func (l *healthLoop) alert(level, code, evidence, detail string) {
	key := l.ID + ":" + code + ":" + evidence
	for _, a := range l.Alerts {
		if a.Key == key {
			return
		}
	}
	l.Alerts = append(l.Alerts, healthAlert{Key: key, Level: level, Code: code, Detail: detail})
}

func failedReceipt(status string) bool {
	return status == "failed" || status == "timed-out" || status == "interrupted"
}

func (l *healthLoop) validReceipt(r *healthReceipt, at time.Time, grace time.Duration) bool {
	validStatus := r.Status == "running" || r.Status == "succeeded" || r.Status == "dry-run" || failedReceipt(r.Status)
	if !validStatus || (r.Source != "schedule" && r.Source != "manual") ||
		r.Started <= 0 || r.Version <= 0 || r.Version > l.Version ||
		time.Unix(r.Started, 0).After(at.Add(grace)) ||
		(r.Status == "running" && r.Finished != nil) ||
		(r.Status != "running" && (r.Finished == nil || *r.Finished < r.Started || time.Unix(*r.Finished, 0).After(at.Add(grace)))) ||
		(r.Status == "succeeded" && r.Dry) || (r.Status == "dry-run" && !r.Dry) ||
		(r.ScheduledFor != nil && (r.Source != "schedule" || *r.ScheduledFor <= 0 || *r.ScheduledFor > r.Started)) {
		return false
	}
	return true
}

func (l *healthLoop) inspectReceipt(r *healthReceipt, at time.Time, grace, staleAfter time.Duration) {
	if r == nil {
		return
	}
	if !l.validReceipt(r, at, grace) {
		l.alert("unknown", "invalid-receipt", r.ID, "Receipt state or timestamps are inconsistent; inspect the database before acting.")
		return
	}
	if failedReceipt(r.Status) {
		l.alert("attention", r.Status, r.ID, "Inspect the last attempt and verify any external effects before retrying.")
	}
	if r.Status == "running" && at.Sub(time.Unix(r.Started, 0)) > staleAfter {
		l.alert("attention", "stale-running", r.ID, "Running receipt exceeded the configured age limit; verify the worker and its effects before retrying.")
	}
}

func (l *healthLoop) evaluate(at time.Time, grace, staleAfter time.Duration) {
	l.Alerts = []healthAlert{}
	l.inspectReceipt(l.LastAttempt, at, grace, staleAfter)
	// A successful manual run cannot conceal the last failed scheduled
	// occurrence. Do not repeat the same alert if it is also the latest run.
	if l.Enabled && l.Trigger == "schedule" && l.LastScheduled != nil &&
		(l.LastAttempt == nil || l.LastAttempt.ID != l.LastScheduled.ID) {
		l.inspectReceipt(l.LastScheduled, at, grace, staleAfter)
	}
	if l.LastExecutionSuccess != nil &&
		(l.LastAttempt == nil || l.LastAttempt.ID != l.LastExecutionSuccess.ID) &&
		(l.LastScheduled == nil || l.LastScheduled.ID != l.LastExecutionSuccess.ID) {
		l.inspectReceipt(l.LastExecutionSuccess, at, grace, staleAfter)
	}
	if (l.Trigger != "schedule" && l.Trigger != "manual") || l.Version <= 0 ||
		(l.Trigger == "schedule" && (l.IntervalMinutes < 1 || l.IntervalMinutes > 525600)) ||
		(l.Trigger == "manual" && l.IntervalMinutes != 0) {
		l.alert("unknown", "invalid-definition", "current", "Loop trigger, interval or revision is invalid; review its definition.")
	}
	if l.Enabled && l.Trigger == "schedule" {
		// Pending checks and admitted receipts have the same persisted
		// Unix-second precision. Do not declare a fractional-second late
		// occurrence that a subsequent stored start cannot substantiate.
		atSecond := at.Unix()
		if l.NextExpected == nil || *l.NextExpected <= 0 {
			l.alert("unknown", "missing-next-expected", "current", "Enabled schedule has no valid next occurrence; inspect scheduler state.")
		} else if atSecond >= *l.NextExpected && atSecond-*l.NextExpected > int64(grace/time.Second) {
			l.alert("attention", "overdue", fmt.Sprint(*l.NextExpected), "Scheduled occurrence exceeded grace; check scheduler or worker capacity. Do not replay uncertain effects.")
		}
	}
	// A late admission is evidence of an overdue occurrence, not a failed
	// command. Keep the exact pending-occurrence key after next_run changes.
	// Only a later on-time completed scheduled receipt can clear the alert;
	// the original due time remains in the durable execution receipt.
	if r := l.UnrecoveredOverdue; r != nil {
		if r.ScheduledFor != nil && l.validReceipt(r, at, grace) {
			l.alert("attention", "overdue", fmt.Sprint(*r.ScheduledFor), "Scheduled occurrence started after grace; inspect scheduler or worker capacity before declaring recovery. Do not replay uncertain effects.")
		} else {
			l.alert("unknown", "invalid-receipt", r.ID, "Late receipt state or timestamps are inconsistent; inspect the database before acting.")
		}
	}
	if len(l.Alerts) > 0 {
		l.State = "attention"
		for _, a := range l.Alerts {
			if a.Level == "unknown" {
				l.State = "unknown"
			}
		}
		return
	}
	switch {
	case l.LastAttempt != nil && l.LastAttempt.Status == "running":
		l.State = "running"
	case !l.Enabled && l.Trigger == "schedule":
		l.State = "paused"
	case l.Trigger == "manual":
		l.State = "manual"
	case l.LastScheduled == nil || l.LastScheduled.Version != l.Version:
		l.State = "awaiting-receipt"
	case l.LastScheduled.Dry:
		l.State = "dry-run-receipt"
	default:
		l.State = "execution-receipt"
	}
}

// Query the current schema only, without migrations or lock creation. The
// URI is constructed rather than concatenated so filenames containing '?' or
// '#' cannot override SQLite's read-only mode.
func readHealth(path string, at time.Time, grace, staleAfter time.Duration) healthReport {
	report := healthReport{CheckedAt: at.Unix(), Status: "unknown", Loops: []healthLoop{}}
	fail := func(reason string) healthReport {
		report.Error = reason
		report.Loops = []healthLoop{}
		return report
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fail("Invalid database path.")
	}
	// The database path is operator-controlled. Open the header descriptor
	// nonblocking and check its actual file type; a FIFO or a replacement
	// between a preliminary stat and open must not hang the watchdog.
	file, err := os.OpenFile(abs, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fail("Database missing or unavailable; check the configured path and read access.")
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return fail("Database path is not an accessible regular file.")
	}
	// The app uses SQLite's default rollback journal. Even mode=ro can
	// create -wal/-shm sidecars when opening a WAL database. Refuse that
	// unsupported mode instead of modifying runtime files or using
	// immutable=1, which would ignore concurrent writes and locking.
	var header [20]byte
	_, readErr := io.ReadFull(file, header[:])
	file.Close()
	if readErr != nil || string(header[:16]) != "SQLite format 3\x00" {
		return fail("Database header unreadable or invalid; check schema and integrity.")
	}
	if header[18] != 1 || header[19] != 1 {
		return fail("Unsupported database journal mode (expected rollback journal); watchdog will not create WAL sidecars.")
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_pragma=busy_timeout(1000)&_pragma=query_only(1)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return fail("Database unavailable; check read access.")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fail("Cannot read database snapshot; check accessibility or active locks.")
	}
	defer tx.Rollback()
	// Check the receipt schema even for an empty loops table. Otherwise an
	// incomplete database could accidentally report no alerts.
	receiptCols, err := tx.QueryContext(ctx, "SELECT id,loop_id,started,finished,source,status,version,dry,scheduled_for FROM runs LIMIT 0")
	if err != nil {
		return fail("Receipt data unavailable; check database schema and integrity.")
	}
	if err = receiptCols.Close(); err != nil {
		return fail("Receipt data unavailable; check database accessibility.")
	}
	// Explicit associations detect orphan rows even if a damaged database
	// omitted its original foreign-key constraints. A missing systems table
	// or orphan receipt must not look like a healthy, empty workspace.
	var orphan bool
	if err := tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM loops l WHERE NOT EXISTS(SELECT 1 FROM systems s WHERE s.id=l.system_id))
		OR EXISTS(SELECT 1 FROM runs r WHERE NOT EXISTS(SELECT 1 FROM loops l WHERE l.id=r.loop_id))`).Scan(&orphan); err != nil {
		return fail("Cannot verify system, loop and receipt associations; check schema and integrity.")
	}
	if orphan {
		return fail("Orphan loop or receipt detected; inspect database integrity before acting.")
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,name,trigger,interval_min,enabled,dry,version,next_run FROM loops ORDER BY rowid")
	if err != nil {
		return fail("Health data unavailable; check database schema and integrity.")
	}
	for rows.Next() {
		var l healthLoop
		if err := rows.Scan(&l.ID, &l.Name, &l.Trigger, &l.IntervalMinutes, &l.Enabled, &l.Dry, &l.Version, &l.NextExpected); err != nil {
			rows.Close()
			return fail("Loop state unreadable; check database schema and integrity.")
		}
		report.Loops = append(report.Loops, l)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fail("Loop state scan incomplete; check database accessibility.")
	}
	for i := range report.Loops {
		l := &report.Loops[i]
		if l.LastAttempt, err = latestHealthReceipt(ctx, tx, l.ID, ""); err != nil {
			return fail("Cannot read last attempt; inspect receipt schema and database accessibility.")
		}
		if l.LastScheduled, err = latestHealthReceipt(ctx, tx, l.ID, " AND source='schedule'"); err != nil {
			return fail("Cannot read scheduled receipt; inspect receipt schema and database accessibility.")
		}
		if l.UnrecoveredOverdue, err = unrecoveredHealthOverdue(ctx, tx, l.ID, l.Version, at, grace); err != nil {
			return fail("Cannot read overdue occurrence evidence; inspect receipt schema and database accessibility.")
		}
		if l.LastExecutionSuccess, err = latestHealthReceipt(ctx, tx, l.ID, " AND status='succeeded' AND dry=0"); err != nil {
			return fail("Cannot read execution evidence; inspect receipt schema and database accessibility.")
		}
		if l.ConsecutiveFailures, err = healthFailureCount(ctx, tx, l.ID, false); err != nil {
			return fail("Cannot read failure evidence; inspect receipt schema and database accessibility.")
		}
		if l.ConsecutiveScheduledFailures, err = healthFailureCount(ctx, tx, l.ID, true); err != nil {
			return fail("Cannot read scheduled failure evidence; inspect receipt schema and database accessibility.")
		}
		l.evaluate(at, grace, staleAfter)
	}
	report.Status = "no-alerts"
	for _, l := range report.Loops {
		if l.State == "unknown" {
			report.Status = "unknown"
			break
		}
		if l.State == "attention" {
			report.Status = "attention"
		}
	}
	return report
}

// filter is a fixed SQL clause selected by the watchdog, never operator input.
func latestHealthReceipt(ctx context.Context, tx *sql.Tx, lid, filter string) (*healthReceipt, error) {
	var r healthReceipt
	err := tx.QueryRowContext(ctx, "SELECT id,started,finished,source,status,version,dry,scheduled_for FROM runs WHERE loop_id=?"+filter+" ORDER BY rowid DESC LIMIT 1", lid).
		Scan(&r.ID, &r.Started, &r.Finished, &r.Source, &r.Status, &r.Version, &r.Dry, &r.ScheduledFor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Read the latest late admission not followed by a known valid on-time
// completed scheduled receipt. NULL (legacy) occurrences, manual attempts,
// failures, in-progress and invalid receipts cannot establish recovery.
// An on-time dry receipt only establishes scheduler recovery, not effects.
func unrecoveredHealthOverdue(ctx context.Context, tx *sql.Tx, lid string, version int, at time.Time, grace time.Duration) (*healthReceipt, error) {
	var r healthReceipt
	seconds := int64(grace / time.Second)
	err := tx.QueryRowContext(ctx, `SELECT id,started,finished,source,status,version,dry,scheduled_for FROM runs
		WHERE loop_id=? AND source='schedule' AND scheduled_for IS NOT NULL
		AND started-scheduled_for>?
		AND rowid>COALESCE((SELECT MAX(rowid) FROM runs WHERE loop_id=? AND source='schedule'
			AND scheduled_for>0 AND started>=scheduled_for AND started-scheduled_for<=?
			AND finished>=started AND finished<=? AND version>0 AND version<=?
			AND ((status='succeeded' AND dry=0) OR (status='dry-run' AND dry=1))),0)
		ORDER BY rowid DESC LIMIT 1`, lid, seconds, lid, seconds, at.Add(grace).Unix(), version).
		Scan(&r.ID, &r.Started, &r.Finished, &r.Source, &r.Status, &r.Version, &r.Dry, &r.ScheduledFor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Count consecutive failed terminal attempts, independently for the scheduled
// stream, so manual experimentation does not reset that stream's failure count.
func healthFailureCount(ctx context.Context, tx *sql.Tx, lid string, scheduled bool) (int, error) {
	scope := ""
	if scheduled {
		scope = " AND source='schedule'"
	}
	const failures = "('failed','timed-out','interrupted')"
	q := "SELECT COUNT(*) FROM runs WHERE loop_id=?" + scope + " AND status IN " + failures +
		" AND rowid>COALESCE((SELECT MAX(rowid) FROM runs WHERE loop_id=?" + scope + " AND status NOT IN " + failures + "),0)"
	var count int
	err := tx.QueryRowContext(ctx, q, lid, lid).Scan(&count)
	return count, err
}

func healthTime(ts *int64) string {
	if ts == nil {
		return "-"
	}
	return time.Unix(*ts, 0).UTC().Format(time.RFC3339)
}

func writeHealth(w io.Writer, report healthReport, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(report)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Health: %s (%d loops; execution receipts only) at %s\n", report.Status, len(report.Loops), healthTime(&report.CheckedAt))
	if report.Error != "" {
		fmt.Fprintln(&out, report.Error)
	}
	for _, l := range report.Loops {
		last, scheduled, success := "none", "none", "none"
		if l.LastAttempt != nil {
			last = l.LastAttempt.Status + "@" + healthTime(&l.LastAttempt.Started)
		}
		if l.LastScheduled != nil {
			scheduled = l.LastScheduled.Status + "@" + healthTime(&l.LastScheduled.Started)
		}
		if l.LastExecutionSuccess != nil {
			success = healthTime(l.LastExecutionSuccess.Finished)
		}
		fmt.Fprintf(&out, "%s %q [%s] rev=%d last=%s scheduled=%s next=%s last-execution-success=%s consecutive-failures=%d/%d-scheduled\n",
			l.ID, l.Name, l.State, l.Version, last, scheduled, healthTime(l.NextExpected), success, l.ConsecutiveFailures, l.ConsecutiveScheduledFailures)
		for _, a := range l.Alerts {
			fmt.Fprintf(&out, "  %s: %s (%s)\n", a.Level, a.Detail, a.Key)
		}
	}
	_, err := io.WriteString(w, out.String())
	return err
}
