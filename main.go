package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

//go:embed index.html
var ui []byte

//go:embed auth.html
var authUI []byte

type System struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Goal        string `json:"goal"`
	Description string `json:"description"`
	Loops       []Loop `json:"loops"`
}
type Loop struct {
	ID             string `json:"id"`
	SystemID       string `json:"system_id"`
	Name           string `json:"name"`
	Trigger        string `json:"trigger"`
	Interval       int    `json:"interval_min"`
	Executor       string `json:"executor"`
	Definition     string `json:"definition"`
	Authority      string `json:"authority"`
	Evaluation     string `json:"evaluation"`
	Enabled        bool   `json:"enabled"`
	Dry            bool   `json:"dry"`
	Next           *int64 `json:"next_run"`
	Version        int    `json:"version"`
	Runs           []Run  `json:"runs"`
	ManagedAgentID string `json:"managed_agent_id,omitempty"`
}
type Run struct {
	ID             string `json:"id"`
	LoopID         string `json:"loop_id"`
	Started        int64  `json:"started"`
	Finished       *int64 `json:"finished"`
	Source         string `json:"source"`
	Dry            bool   `json:"dry"`
	Status         string `json:"status"`
	Output         string `json:"output"`
	Version        int    `json:"version"`
	Executor       string `json:"executor"`
	ExecutorDigest string `json:"executor_digest"`
	ExitCode       *int   `json:"exit_code"`
	ScheduledFor   *int64 `json:"scheduled_for"`
}
type Config struct {
	Executors map[string]Executor `json:"executors"`
}
type Executor struct {
	Path           string   `json:"path"`
	Args           []string `json:"args"`
	Dir            string   `json:"dir"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	Environment    []string `json:"environment"` // names explicitly inherited by server operator only
	PromptFile     string   `json:"prompt_file,omitempty"`
	RuntimeInput   string   `json:"runtime_input,omitempty"`
	PromptTemplate string   `json:"-"`
	PromptSHA      string   `json:"-"`
}
type App struct {
	db          *sql.DB
	cfg         Config
	address     string
	workers     chan struct{}
	lock        *os.File
	wg          sync.WaitGroup
	claimMu     sync.Mutex
	authLimiter limiter
	ctx         context.Context
	cancel      context.CancelFunc
}

func now() int64 { return time.Now().Unix() }
func validateExecutor(e Executor) error {
	if !filepath.IsAbs(e.Path) || !filepath.IsAbs(e.Dir) || e.TimeoutSeconds < 1 || e.TimeoutSeconds > 3600 {
		return errors.New("executor requires absolute path, absolute working directory, and timeout 1–3600 seconds")
	}
	if len(e.Args) > 64 || len(e.Environment) > 64 {
		return errors.New("executor configuration too large")
	}
	for _, a := range e.Args {
		if strings.ContainsRune(a, 0) || len(a) > 8192 {
			return errors.New("invalid argv")
		}
	}
	for _, n := range e.Environment {
		if n == "" || strings.ContainsAny(n, "=\x00") {
			return errors.New("invalid environment name")
		}
	}
	return nil
}

// Only the operator-configured text file within the fixed working directory
// is read. API clients cannot request file paths; output is authenticated.
func loadPrompt(e *Executor) error {
	if len(e.RuntimeInput) > 500 {
		return errors.New("runtime input description too long")
	}
	if e.PromptFile == "" {
		return nil
	}
	if !filepath.IsAbs(e.PromptFile) || filepath.Ext(e.PromptFile) != ".txt" {
		return errors.New("prompt_file must be an absolute .txt path")
	}
	dir, err := filepath.EvalSymlinks(e.Dir)
	if err != nil {
		return errors.New("invalid prompt working directory")
	}
	path, err := filepath.EvalSymlinks(e.PromptFile)
	if err != nil {
		return errors.New("prompt file unavailable")
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("prompt file must be within working directory")
	}
	f, err := openRegularRead(path)
	if err != nil {
		return errors.New("prompt file unavailable")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return errors.New("prompt must be a regular text file no larger than 8 KiB")
	}
	b, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil || len(b) > 8192 || !utf8.Valid(b) {
		return errors.New("invalid prompt text")
	}
	h := sha256.Sum256(b)
	e.PromptSHA = hex.EncodeToString(h[:])
	e.PromptTemplate = string(b)
	return nil
}

// Regular files only; O_NONBLOCK avoids hanging if a path is replaced with
// a FIFO between the metadata check and open.
func openRegularRead(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("input must be an existing regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("input must be a regular file")
	}
	return f, nil
}

func loadConfig(path string) (Config, error) {
	cfg := Config{Executors: map[string]Executor{}}
	if path == "" {
		return cfg, nil
	}
	f, err := openRegularRead(path)
	if err != nil {
		return cfg, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 1<<20))
	d.DisallowUnknownFields()
	if err = d.Decode(&cfg); err != nil {
		return cfg, err
	}
	if d.Decode(new(any)) != io.EOF {
		return cfg, errors.New("trailing config data")
	}
	for name, e := range cfg.Executors {
		if strings.TrimSpace(name) != name || name == "" || len(name) > 100 {
			return cfg, errors.New("invalid executor name")
		}
		if err = validateExecutor(e); err != nil {
			return cfg, fmt.Errorf("executor %q: %w", name, err)
		}
		if err = loadPrompt(&e); err != nil {
			return cfg, fmt.Errorf("executor %q: %w", name, err)
		}
		cfg.Executors[name] = e
	}
	return cfg, nil
}
func openApp(path, address string, cfg Config) (*App, error) {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, errors.New("database already in use by another instance")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		lock.Close()
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		lock.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{db: db, cfg: cfg, address: address, workers: make(chan struct{}, 4), lock: lock, ctx: ctx, cancel: cancel}
	if err = a.init(); err != nil {
		cancel()
		db.Close()
		lock.Close()
		return nil, err
	}
	return a, nil
}
func (a *App) close() {
	a.cancel()
	a.claimMu.Lock()
	a.claimMu.Unlock()
	a.wg.Wait()
	a.db.Close()
	a.lock.Close()
}
func (a *App) Handler() http.Handler { return http.HandlerFunc(a.serve) }
func (a *App) runScheduler() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			a.tick()
		}
	}
}
func main() {
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := runAgentCLI(ctx, os.Args[2:], os.Stdin, os.Stdout, os.Getenv); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "plan" {
		if err := runPlan(os.Args[2:], os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	dbPath := flag.String("db", "autonomy-go.sqlite3", "SQLite database path")
	addr := flag.String("listen", "127.0.0.1:8796", "loopback HTTP address")
	config := flag.String("config", "", "operator-managed executor allowlist JSON")
	health := flag.Bool("health", false, "read-only independent receipt and schedule health check; does not start the app")
	healthJSON := flag.Bool("health-json", false, "emit health report as JSON")
	healthGrace := flag.Duration("health-grace", 2*time.Minute, "scheduled occurrence grace period")
	healthStale := flag.Duration("health-stale-after", 65*time.Minute, "maximum age of running receipt")
	flag.Parse()
	if *health {
		if flag.NArg() != 0 || *healthGrace < 0 || *healthStale <= 0 {
			fmt.Fprintln(os.Stderr, "Invalid health arguments: grace must be nonnegative, stale age positive.")
			os.Exit(2)
		}
		r := readHealth(*dbPath, time.Now(), *healthGrace, *healthStale)
		if err := writeHealth(os.Stdout, r, *healthJSON); err != nil {
			os.Exit(2)
		}
		os.Exit(r.exitCode())
	}
	// Do not accidentally start a scheduler when a watchdog-specific flag was
	// supplied without selecting health mode.
	healthOnly := false
	flag.Visit(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, "health-") {
			healthOnly = true
		}
	})
	if healthOnly {
		fmt.Fprintln(os.Stderr, "Health flags require -health; no app started.")
		os.Exit(2)
	}
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected positional argument; no app started. Use autonomy plan or -health for read-only checks.")
		os.Exit(2)
	}
	host, port, err := net.SplitHostPort(*addr)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("listen must be an explicit loopback IP and port")
	}
	if _, err = strconv.ParseUint(port, 10, 16); err != nil || port == "0" {
		log.Fatal("invalid port")
	}
	cfg, err := loadConfig(*config)
	if err != nil {
		log.Fatal(err)
	}
	a, err := openApp(*dbPath, *addr, cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer a.close()
	go a.runScheduler()
	s := &http.Server{Addr: *addr, Handler: a.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	log.Printf("Autonomy listening on http://%s", *addr)
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-sig.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	}()
	if err = s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Print(err)
	}
}
