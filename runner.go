package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

var errBusy = errors.New("loop already running or worker capacity reached")

type capped struct {
	mu        sync.Mutex
	b         bytes.Buffer
	truncated bool
}

func (c *capped) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	remaining := 32768 - c.b.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
			c.truncated = true
		}
		c.b.Write(p)
	} else if n > 0 {
		c.truncated = true
	}
	return n, nil
}
func (c *capped) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.b.String()
	if c.truncated {
		s += "\n[output truncated]"
	}
	return s
}
func digest(e Executor) string {
	b, _ := json.Marshal(e)
	if e.PromptSHA != "" {
		b = append(b, []byte("\n"+e.PromptSHA)...)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// runInGroup waits for the direct child using file-backed stdout/stderr, not
// exec's copy goroutines. Otherwise a background child holding a pipe can
// delay Wait until the command deadline even though its parent already exited.
// Kill remaining members of the owned process group before releasing the run.
// Descendants which daemonize into another process group are not contained.
func runInGroup(cmd *exec.Cmd, buf *capped) (error, bool, string) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return err, false, ""
	}
	cmd.Stdout = writer
	cmd.Stderr = writer
	drained := make(chan struct{})
	go func() { _, _ = io.Copy(buf, reader); close(drained) }()
	if err = cmd.Start(); err != nil {
		writer.Close()
		reader.Close()
		<-drained
		return err, false, ""
	}
	// Only the child owns its copy of the write end.
	writer.Close()
	waitErr := cmd.Wait()
	// Once the direct parent exits, reap the remaining group rather than
	// finalizing a successful receipt while children can still mutate state.
	groupErr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	interrupted := groupErr == nil
	note := "Parent exited; remaining process-group members were terminated."
	if groupErr != nil && !errors.Is(groupErr, syscall.ESRCH) {
		interrupted = true
		note = "Parent exited; process-group cleanup could not be verified."
	}
	// A descendant outside the group can hold the pipe; do not wait forever
	// or claim containment. Preserve whatever output was already drained.
	select {
	case <-drained:
	case <-time.After(time.Second):
		interrupted = true
		note = "Output pipe remained open after process-group cleanup; descendant containment uncertain."
		reader.Close()
		<-drained
	}
	reader.Close()
	return waitErr, interrupted, note
}
func execute(ctx context.Context, e Executor, publish func(string)) (string, string, *int) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(e.TimeoutSeconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.Path, e.Args...)
	cmd.Dir = e.Dir
	cmd.Env = []string{}
	for _, key := range e.Environment {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	// Each command gets its own process group so timeout cancels descendants.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	buf := &capped{}
	done := make(chan struct{})
	published := make(chan struct{})
	go func() {
		defer close(published)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		last := ""
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				s := buf.String()
				if s != last {
					last = s
					if publish != nil {
						publish(s)
					}
				}
			}
		}
	}()
	err, groupInterrupted, cleanupNote := runInGroup(cmd, buf)
	close(done)
	<-published
	out := buf.String()
	var code *int
	if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() >= 0 {
		n := cmd.ProcessState.ExitCode()
		code = &n
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "timed-out", fmt.Sprintf("Command timed out after %ds.\n%s", e.TimeoutSeconds, out), nil
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return "interrupted", "Run canceled by service shutdown.\n" + out, nil
	}
	if groupInterrupted {
		return "interrupted", cleanupNote + " Outcome uncertain; schedule paused.\n" + out, nil
	}
	if err != nil {
		return "failed", fmt.Sprintf("Command failed: %v\n%s", err, out), code
	}
	return "succeeded", "Command exited 0; business outcome not independently verified.\n" + out, code
}
func (a *App) claim(lid, source string, manualDry bool) (Run, Executor, error) {
	a.claimMu.Lock()
	defer a.claimMu.Unlock()
	if a.ctx.Err() != nil {
		return Run{}, Executor{}, a.ctx.Err()
	}
	select {
	case a.workers <- struct{}{}:
	default:
		return Run{}, Executor{}, errBusy
	}
	release := true
	defer func() {
		if release {
			<-a.workers
		}
	}()
	tx, err := a.db.Begin()
	if err != nil {
		return Run{}, Executor{}, err
	}
	defer tx.Rollback()
	l, err := scanLoop(tx.QueryRow("SELECT "+loopCols+" FROM loops WHERE id=?", lid))
	if err != nil {
		return Run{}, Executor{}, err
	}
	if source == "schedule" && (!l.Enabled || l.Trigger != "schedule" || l.Next == nil || *l.Next > now()) {
		return Run{}, Executor{}, errors.New("loop is not due")
	}
	var n int
	if err = tx.QueryRow("SELECT COUNT(*) FROM runs WHERE loop_id=? AND status='running'", lid).Scan(&n); err != nil {
		return Run{}, Executor{}, err
	}
	if n > 0 {
		return Run{}, Executor{}, errBusy
	}
	dry := manualDry
	if source == "schedule" {
		dry = l.Dry
	}
	e, exists := a.cfg.Executors[l.Executor]
	promptDrift := false
	if exists && !dry && e.PromptFile != "" {
		current := e
		if loadPrompt(&current) != nil || current.PromptSHA != e.PromptSHA {
			promptDrift = true
		}
	}
	fp := ""
	if exists {
		fp = digest(e)
	}
	if !dry && !exists && source == "manual" {
		return Run{}, Executor{}, errors.New("no operator-configured executor")
	}
	agentID, hold, err := a.liveAdmission(tx, l, source, dry, e, exists, promptDrift)
	if err != nil {
		return Run{}, Executor{}, err
	}
	if hold != "" {
		if err = holdLiveLoop(tx, lid, hold); err != nil {
			return Run{}, Executor{}, err
		}
		if err = tx.Commit(); err != nil {
			return Run{}, Executor{}, err
		}
		return Run{}, Executor{}, errMissionForbidden
	}
	r := Run{ID: id(), LoopID: lid, Started: now(), Source: source, Dry: dry, Status: "running", Version: l.Version, Executor: l.Executor, ExecutorDigest: fp}
	// Save the exact admitted occurrence before next_run advances in this
	// transaction. A manual attempt has no scheduled occurrence.
	if source == "schedule" {
		r.ScheduledFor = l.Next
	}
	if _, err = tx.Exec("INSERT INTO runs(id,loop_id,started,finished,source,dry,status,output,version,executor,executor_digest,scheduled_for) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", r.ID, lid, r.Started, nil, source, dry, r.Status, "", r.Version, r.Executor, r.ExecutorDigest, r.ScheduledFor); err != nil {
		return Run{}, Executor{}, err
	}
	if agentID != "" {
		if _, err = tx.Exec("INSERT INTO mission_live_admissions(run_id,agent_id,admitted_at) VALUES(?,?,?)", r.ID, agentID, r.Started); err != nil {
			return Run{}, Executor{}, err
		}
	}
	if promptDrift {
		e.PromptSHA = "!drift"
		if _, err = tx.Exec("UPDATE loops SET enabled=0,next_run=NULL WHERE id=?", lid); err != nil {
			return Run{}, Executor{}, err
		}
	} else if source == "schedule" {
		if _, err = tx.Exec("UPDATE loops SET next_run=? WHERE id=?", now()+int64(l.Interval)*60, lid); err != nil {
			return Run{}, Executor{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return Run{}, Executor{}, err
	}
	release = false
	a.wg.Add(1)
	return r, e, nil
}
func (a *App) finish(r Run, e Executor) Run {
	defer func() { <-a.workers; a.wg.Done() }()
	switch {
	case r.Dry:
		r.Status = "dry-run"
		r.Output = "Dry run recorded; no command executed."
		if r.ExecutorDigest == "" {
			r.Output += " No executor configured."
		}
	case e.PromptSHA == "!drift":
		r.Status = "failed"
		r.Output = "Configured prompt changed since startup; no command executed. Loop paused; restart after reviewing template."
	case r.ExecutorDigest == "":
		r.Status = "failed"
		r.Output = "Configured executor no longer exists; no command run."
	default:
		r.Status, r.Output, r.ExitCode = execute(a.ctx, e, func(output string) {
			if _, err := a.db.Exec("UPDATE runs SET output=? WHERE id=? AND status='running'", output, r.ID); err != nil {
				log.Printf("live log update failed for %s", r.ID)
			}
		})
	}
	t := now()
	r.Finished = &t
	tx, err := a.db.Begin()
	if err == nil {
		if r.Status == "interrupted" || r.Status == "timed-out" {
			_, err = tx.Exec("UPDATE loops SET enabled=0,next_run=NULL WHERE id=?", r.LoopID)
			if err == nil {
				_, err = tx.Exec("INSERT OR IGNORE INTO mission_live_uncertainty(loop_id,detected_at,reason) SELECT loop_id,?,'uncertain interrupted or timed-out run; owner review required' FROM mission_live_bindings WHERE loop_id=?", now(), r.LoopID)
				if err == nil {
					_, err = tx.Exec("UPDATE mission_live_bindings SET status='held',held_reason='uncertain interrupted or timed-out run; owner review required',updated_at=? WHERE loop_id=?", now(), r.LoopID)
				}
			}
			if err == nil {
				_, err = tx.Exec("UPDATE loops SET dry=1 WHERE id=? AND id IN (SELECT loop_id FROM mission_live_bindings WHERE status='held')", r.LoopID)
			}

		}
		// A failed real grant-admitted command may already have had effects.
		// Never retry that grant automatically; legacy owner schedules retain
		// their existing behavior because only admitted agent runs match.
		if err == nil && r.Status == "failed" && !r.Dry {
			reason := "failed scheduled command; effects unverified; owner review required"
			_, err = tx.Exec("INSERT OR IGNORE INTO mission_live_uncertainty(loop_id,detected_at,reason) SELECT b.loop_id,?,? FROM mission_live_bindings b JOIN mission_live_admissions a ON a.agent_id=b.agent_id AND a.run_id=? WHERE b.loop_id=?", t, reason, r.ID, r.LoopID)
			if err == nil {
				_, err = tx.Exec("UPDATE mission_live_bindings SET status='held',held_reason=?,updated_at=? WHERE loop_id=? AND EXISTS(SELECT 1 FROM mission_live_admissions WHERE run_id=?)", reason, t, r.LoopID, r.ID)
			}
			if err == nil {
				_, err = tx.Exec("UPDATE loops SET enabled=0,dry=1,next_run=NULL WHERE id=? AND EXISTS(SELECT 1 FROM mission_live_admissions WHERE run_id=?)", r.LoopID, r.ID)
			}
		}
		if err == nil {
			_, err = tx.Exec("UPDATE runs SET status=?,output=?,finished=?,exit_code=? WHERE id=? AND status='running'", r.Status, r.Output, t, r.ExitCode, r.ID)
		}
		if err == nil {
			err = recordOutcome(tx, r)
		}
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
	}
	if err != nil {
		log.Printf("receipt write failed for %s: %v", r.ID, err)
		r.Status = "unknown"
		r.Output = "Could not persist receipt; outcome unknown."
	}
	return r
}
func (a *App) tick() {
	if err := a.holdExpiredGrants(); err != nil {
		log.Printf("grant expiry reconciliation failed: %v", err)
		return
	}
	rows, err := a.db.Query("SELECT id FROM loops WHERE enabled=1 AND trigger='schedule' AND next_run<=? ORDER BY next_run", now())
	if err != nil {
		log.Printf("scheduler query failed: %v", err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, lid := range ids {
		r, e, err := a.claim(lid, "schedule", false)
		if err == nil {
			go a.finish(r, e)
		}
	}
}
