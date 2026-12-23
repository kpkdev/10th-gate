// Package history is the global sprint-history store (~/.tgate/history.db,
// per the product spec's file layout). The per-sprint events.jsonl is the
// audit trail; history.db is the cross-project measurement table: which
// seat assignments, stacks, and gate budgets actually converged. It is
// append-only, harness-written only — models never touch it.
package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Entry is one recorded sprint run (a sprint may appear more than once when
// an intervention was answered and the sprint resumed: each run is a row).
type Entry struct {
	ID               int64 // row id, set on read-back
	RecordedAt       time.Time
	ProjectRoot      string
	TechStack        string
	Sprint           int
	SpecHash         string
	SchemaVersion    string
	Passed           bool
	Outcome          string // "passed" or the terminal intervention type
	Events           int
	Phases           int
	FixCycles        int
	GateFailures     int
	Reviews          int
	DegenerateEmpty  int
	BlockingFindings int
	Interventions    int
	GenerationMS     int64
	ReviewMS         int64
	GateMS           int64
	TotalMS          int64
	Verdicts         []string // JSON array, e.g. ["FAILED","PASSED"]
	Models           map[string]string
	PhaseMetrics     []json.RawMessage // per-phase metrics events, raw
}

const schema = `
CREATE TABLE IF NOT EXISTS sprints (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  recorded_at       TEXT NOT NULL,
  project_root      TEXT NOT NULL,
  tech_stack        TEXT NOT NULL,
  sprint            INTEGER NOT NULL,
  spec_hash         TEXT NOT NULL DEFAULT '',
  schema_version    TEXT NOT NULL DEFAULT '',
  passed            INTEGER NOT NULL,
  outcome           TEXT NOT NULL,
  events            INTEGER NOT NULL DEFAULT 0,
  phases            INTEGER NOT NULL DEFAULT 0,
  fix_cycles        INTEGER NOT NULL DEFAULT 0,
  gate_failures     INTEGER NOT NULL DEFAULT 0,
  reviews           INTEGER NOT NULL DEFAULT 0,
  degenerate_empty  INTEGER NOT NULL DEFAULT 0,
  blocking_findings INTEGER NOT NULL DEFAULT 0,
  interventions     INTEGER NOT NULL DEFAULT 0,
  generation_ms     INTEGER NOT NULL DEFAULT 0,
  review_ms         INTEGER NOT NULL DEFAULT 0,
  gate_ms           INTEGER NOT NULL DEFAULT 0,
  total_ms          INTEGER NOT NULL DEFAULT 0,
  verdicts          TEXT NOT NULL DEFAULT '[]',
  models            TEXT NOT NULL DEFAULT '{}',
  phase_metrics     TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS sprints_project ON sprints(project_root, sprint);
CREATE INDEX IF NOT EXISTS sprints_stack ON sprints(tech_stack);
`

type DB struct {
	sql *sql.DB
}

// Open opens (and migrates) the history database. ":memory:" is supported
// for tests; the pool is pinned to one connection because each pooled
// connection would otherwise see a private in-memory database.
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, fmt.Errorf("history: empty database path")
	}
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}
	if _, err := db.Exec(`PRAGMA busy_timeout = 5000;`); err != nil {
		db.Close()
		return nil, err
	}
	if path != ":memory:" {
		_, _ = db.Exec(`PRAGMA journal_mode = WAL;`)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &DB{sql: db}, nil
}

func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	return d.sql.Close()
}

// Record appends one sprint-run row. The write is best-effort by design at
// the call site: a history outage must not fail a sprint.
func (d *DB) Record(ctx context.Context, e Entry) (int64, error) {
	if e.ProjectRoot == "" {
		return 0, fmt.Errorf("history: project root is required")
	}
	if e.Sprint < 1 {
		return 0, fmt.Errorf("history: sprint must be positive")
	}
	if e.RecordedAt.IsZero() {
		e.RecordedAt = time.Now().UTC()
	}
	verdicts, err := json.Marshal(e.Verdicts)
	if err != nil {
		return 0, err
	}
	if e.Verdicts == nil {
		verdicts = []byte("[]")
	}
	models, err := json.Marshal(e.Models)
	if err != nil {
		return 0, err
	}
	if e.Models == nil {
		models = []byte("{}")
	}
	phases, err := json.Marshal(e.PhaseMetrics)
	if err != nil {
		return 0, err
	}
	if e.PhaseMetrics == nil {
		phases = []byte("[]")
	}
	res, err := d.sql.ExecContext(ctx, `
		INSERT INTO sprints (recorded_at, project_root, tech_stack, sprint, spec_hash,
			schema_version, passed, outcome, events, phases, fix_cycles, gate_failures,
			reviews, degenerate_empty, blocking_findings, interventions,
			generation_ms, review_ms, gate_ms, total_ms, verdicts, models, phase_metrics)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.RecordedAt.UTC().Format(time.RFC3339), e.ProjectRoot, e.TechStack, e.Sprint,
		e.SpecHash, e.SchemaVersion, boolToInt(e.Passed), e.Outcome, e.Events, e.Phases,
		e.FixCycles, e.GateFailures, e.Reviews, e.DegenerateEmpty, e.BlockingFindings,
		e.Interventions, e.GenerationMS, e.ReviewMS, e.GateMS, e.TotalMS,
		string(verdicts), string(models), string(phases))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// List returns the most recent entries across all projects, newest first.
func (d *DB) List(ctx context.Context, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, recorded_at, project_root, tech_stack, sprint, spec_hash, schema_version,
			passed, outcome, events, phases, fix_cycles, gate_failures, reviews,
			degenerate_empty, blocking_findings, interventions,
			generation_ms, review_ms, gate_ms, total_ms, verdicts, models, phase_metrics
		FROM sprints ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var passed int
		var at string
		var verdicts, models, phases string
		if err := rows.Scan(&e.ID, &at, &e.ProjectRoot, &e.TechStack, &e.Sprint, &e.SpecHash,
			&e.SchemaVersion, &passed, &e.Outcome, &e.Events, &e.Phases, &e.FixCycles,
			&e.GateFailures, &e.Reviews, &e.DegenerateEmpty, &e.BlockingFindings,
			&e.Interventions, &e.GenerationMS, &e.ReviewMS, &e.GateMS, &e.TotalMS,
			&verdicts, &models, &phases); err != nil {
			return nil, err
		}
		e.Passed = passed == 1
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			e.RecordedAt = t
		}
		_ = json.Unmarshal([]byte(verdicts), &e.Verdicts)
		_ = json.Unmarshal([]byte(models), &e.Models)
		_ = json.Unmarshal([]byte(phases), &e.PhaseMetrics)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListProject returns the most recent entries for one project root.
func (d *DB) ListProject(ctx context.Context, projectRoot string, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, recorded_at, project_root, tech_stack, sprint, spec_hash, schema_version,
			passed, outcome, events, phases, fix_cycles, gate_failures, reviews,
			degenerate_empty, blocking_findings, interventions,
			generation_ms, review_ms, gate_ms, total_ms, verdicts, models, phase_metrics
		FROM sprints WHERE project_root = ? ORDER BY id DESC LIMIT ?`, projectRoot, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var passed int
		var at string
		var verdicts, models, phases string
		if err := rows.Scan(&e.ID, &at, &e.ProjectRoot, &e.TechStack, &e.Sprint, &e.SpecHash,
			&e.SchemaVersion, &passed, &e.Outcome, &e.Events, &e.Phases, &e.FixCycles,
			&e.GateFailures, &e.Reviews, &e.DegenerateEmpty, &e.BlockingFindings,
			&e.Interventions, &e.GenerationMS, &e.ReviewMS, &e.GateMS, &e.TotalMS,
			&verdicts, &models, &phases); err != nil {
			return nil, err
		}
		e.Passed = passed == 1
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			e.RecordedAt = t
		}
		_ = json.Unmarshal([]byte(verdicts), &e.Verdicts)
		_ = json.Unmarshal([]byte(models), &e.Models)
		_ = json.Unmarshal([]byte(phases), &e.PhaseMetrics)
		out = append(out, e)
	}
	return out, rows.Err()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
