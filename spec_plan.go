package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const maxSpecBytes = 64 << 10
const planDBTimeout = 3 * time.Second

var specID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

type systemSpec struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		ID string `yaml:"id"`
	} `yaml:"metadata"`
	Spec struct {
		Name        string     `yaml:"name"`
		Goal        string     `yaml:"goal"`
		Description string     `yaml:"description"`
		Loops       []loopSpec `yaml:"loops"`
	} `yaml:"spec"`
}

type loopSpec struct {
	ID      string `yaml:"id"`
	Name    string `yaml:"name"`
	Trigger struct {
		Type     string `yaml:"type"`
		Interval int    `yaml:"intervalMinutes"`
	} `yaml:"trigger"`
	Script struct {
		Ref string `yaml:"ref"`
	} `yaml:"script"`
	Enabled    *bool    `yaml:"enabled"`
	DryRun     *bool    `yaml:"dryRun"`
	Definition string   `yaml:"definition"`
	Authority  string   `yaml:"authority"`
	Evaluation string   `yaml:"evaluation"`
	SecretRefs []string `yaml:"secretRefs"`
}

type planChange struct {
	Kind   string   `json:"kind"`
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Action string   `json:"action"`
	Fields []string `json:"changed_fields,omitempty"`
}

type specPlan struct {
	SHA256   string       `json:"spec_sha256"`
	ReadOnly bool         `json:"read_only"`
	Changes  []planChange `json:"changes"`
}

// Stable IDs are scoped by kind and system ID; no implicit name matching or adoption.
func stableSpecID(kind, system, loop string) string {
	sum := sha256.Sum256([]byte("autonomy/v1/" + kind + "/" + system + "/" + loop))
	return hex.EncodeToString(sum[:16])
}

func safeYAMLTree(n *yaml.Node, depth int, count *int) bool {
	*count++
	if depth > 20 || *count > 2000 || n.Anchor != "" || n.Kind == yaml.AliasNode || n.Tag == "!!merge" {
		return false
	}
	for _, child := range n.Content {
		if !safeYAMLTree(child, depth+1, count) {
			return false
		}
	}
	return true
}

func parseSystemSpec(data []byte, cfg Config) (System, error) {
	var result System
	if len(data) == 0 || len(data) > maxSpecBytes {
		return result, errors.New("spec must be 1–65536 bytes")
	}
	var tree yaml.Node
	if err := yaml.Unmarshal(data, &tree); err != nil {
		return result, errors.New("invalid YAML spec")
	}
	count := 0
	if !safeYAMLTree(&tree, 0, &count) {
		return result, errors.New("YAML aliases, anchors, merge keys or excessive nesting are not supported")
	}
	var doc systemSpec
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&doc); err != nil || decoder.Decode(new(any)) != io.EOF {
		// Do not echo parser messages containing arbitrary spec values.
		return result, errors.New("expected one strict autonomy/v1 System document with known fields")
	}
	if doc.APIVersion != "autonomy/v1" || doc.Kind != "System" || !specID.MatchString(doc.Metadata.ID) {
		return result, errors.New("expected autonomy/v1 System and a lowercase slug metadata.id")
	}
	name, goal := strings.TrimSpace(doc.Spec.Name), strings.TrimSpace(doc.Spec.Goal)
	if name == "" || len(name) > 100 || goal == "" || len(goal) > 4000 || len(doc.Spec.Description) > 4000 {
		return result, errors.New("invalid system name, goal or description")
	}
	if len(doc.Spec.Loops) == 0 || len(doc.Spec.Loops) > 100 {
		return result, errors.New("spec requires 1–100 loops")
	}
	result = System{ID: stableSpecID("system", doc.Metadata.ID, ""), Name: name, Goal: goal, Description: doc.Spec.Description, Loops: []Loop{}}
	seen := map[string]bool{}
	app := App{cfg: cfg}
	for i, item := range doc.Spec.Loops {
		if !specID.MatchString(item.ID) || seen[item.ID] {
			return System{}, fmt.Errorf("loop %d has invalid or duplicate ID", i+1)
		}
		seen[item.ID] = true
		if item.Enabled == nil || *item.Enabled || item.DryRun == nil || !*item.DryRun {
			return System{}, fmt.Errorf("loop %d must explicitly set enabled: false and dryRun: true", i+1)
		}
		if len(item.SecretRefs) > 0 {
			return System{}, fmt.Errorf("loop %d secret references are not supported yet; configure secrets with the operator executor", i+1)
		}
		if item.Script.Ref == "" || strings.TrimSpace(item.Authority) == "" || strings.TrimSpace(item.Evaluation) == "" {
			return System{}, fmt.Errorf("loop %d needs script reference, authority and evaluation", i+1)
		}
		if item.Trigger.Type == "manual" && item.Trigger.Interval != 0 {
			return System{}, fmt.Errorf("loop %d manual trigger cannot include an interval", i+1)
		}
		l := Loop{ID: stableSpecID("loop", doc.Metadata.ID, item.ID), SystemID: result.ID, Name: item.Name, Trigger: item.Trigger.Type, Interval: item.Trigger.Interval, Executor: item.Script.Ref, Definition: item.Definition, Authority: item.Authority, Evaluation: item.Evaluation, Dry: true}
		if err := app.validateLoop(&l); err != nil {
			return System{}, fmt.Errorf("loop %d: %w", i+1, err)
		}
		result.Loops = append(result.Loops, l)
	}
	return result, nil
}

func sameFields(pairs ...[3]string) []string {
	var changes []string
	for _, p := range pairs {
		if p[1] != p[2] {
			changes = append(changes, p[0])
		}
	}
	return changes
}

func action(fields []string) string {
	if len(fields) == 0 {
		return "unchanged"
	}
	return "review-update"
}

func makeSpecPlan(data []byte, desired System, current []System) specPlan {
	hash := sha256.Sum256(data)
	p := specPlan{SHA256: hex.EncodeToString(hash[:]), ReadOnly: true, Changes: []planChange{}}
	var existing *System
	for i := range current {
		if current[i].ID == desired.ID {
			existing = &current[i]
		} else if current[i].Name == desired.Name {
			p.Changes = append(p.Changes, planChange{Kind: "system", ID: current[i].ID, Name: current[i].Name, Action: "name-conflict"})
		}
	}
	sc := planChange{Kind: "system", ID: desired.ID, Name: desired.Name, Action: "create"}
	if existing != nil {
		sc.Fields = sameFields([3]string{"name", existing.Name, desired.Name}, [3]string{"goal", existing.Goal, desired.Goal}, [3]string{"description", existing.Description, desired.Description})
		sc.Action = action(sc.Fields)
	}
	p.Changes = append(p.Changes, sc)
	existingLoops := map[string]Loop{}
	for _, system := range current {
		for _, loop := range system.Loops {
			existingLoops[loop.ID] = loop
		}
	}
	described := map[string]bool{}
	for _, loop := range desired.Loops {
		described[loop.ID] = true
		lc := planChange{Kind: "loop", ID: loop.ID, Name: loop.Name, Action: "create"}
		if existing != nil {
			for _, old := range existing.Loops {
				if old.ID != loop.ID && old.Name == loop.Name {
					p.Changes = append(p.Changes, planChange{Kind: "loop", ID: old.ID, Name: old.Name, Action: "name-conflict"})
				}
			}
		}
		if old, ok := existingLoops[loop.ID]; ok {
			if old.SystemID != desired.ID {
				lc.Action = "id-conflict"
			} else {
				lc.Fields = sameFields([3]string{"name", old.Name, loop.Name}, [3]string{"trigger", old.Trigger, loop.Trigger}, [3]string{"executor", old.Executor, loop.Executor}, [3]string{"definition", old.Definition, loop.Definition}, [3]string{"authority", old.Authority, loop.Authority}, [3]string{"evaluation", old.Evaluation, loop.Evaluation})
				if old.Interval != loop.Interval {
					lc.Fields = append(lc.Fields, "interval")
				}
				if old.Enabled != loop.Enabled {
					lc.Fields = append(lc.Fields, "enabled")
				}
				if old.Dry != loop.Dry {
					lc.Fields = append(lc.Fields, "dry")
				}
				lc.Action = action(lc.Fields)
			}
		}
		p.Changes = append(p.Changes, lc)
	}
	if existing != nil {
		for _, loop := range existing.Loops {
			if !described[loop.ID] {
				p.Changes = append(p.Changes, planChange{Kind: "loop", ID: loop.ID, Name: loop.Name, Action: "preserve-unmanaged"})
			}
		}
	}
	return p
}

// Reads only definitions, with one read-only transaction. Never opens an App,
// initializes tables, touches receipts, starts a scheduler or changes authority.
func readPlanState(path string) ([]System, error) {
	if path == "" {
		return []System{}, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("database must be an existing regular file")
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), planDBTimeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT id,name,goal,description FROM systems ORDER BY id")
	if err != nil {
		return nil, err
	}
	var systems []System
	for rows.Next() {
		var s System
		if err = rows.Scan(&s.ID, &s.Name, &s.Goal, &s.Description); err != nil {
			rows.Close()
			return nil, err
		}
		systems = append(systems, s)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range systems {
		rows, err = tx.QueryContext(ctx, "SELECT "+loopCols+" FROM loops WHERE system_id=? ORDER BY id", systems[i].ID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			l, e := scanLoop(rows)
			if e != nil {
				rows.Close()
				return nil, e
			}
			systems[i].Loops = append(systems[i].Loops, l)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return systems, nil
}

func runPlan(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("plan", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	specPath := flags.String("spec", "", "path to a versioned System YAML")
	configPath := flags.String("config", "", "operator executor allowlist")
	dbPath := flags.String("db", "", "optional existing database to compare (read-only)")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *specPath == "" || *configPath == "" {
		return errors.New("usage: autonomy plan -spec system.yaml -config executors.json [-db existing.sqlite3]")
	}
	f, err := os.Open(*specPath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("spec must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSpecBytes+1))
	if err != nil {
		return err
	}
	cfg, err := loadConfig(*configPath)
	if err != nil {
		return err
	}
	desired, err := parseSystemSpec(data, cfg)
	if err != nil {
		return err
	}
	current, err := readPlanState(*dbPath)
	if err != nil {
		return err
	}
	plan := makeSpecPlan(data, desired, current)
	for i := range plan.Changes {
		sort.Strings(plan.Changes[i].Fields)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(plan)
}
