// Package gotchas is the stack-scoped institutional memory: a small SQLite
// database of durable lessons, deduplicated on (tech_stack, normalized what),
// retrieved by keyword overlap, and captured from harness failures with a
// small-model summarization call. Project-specific drift stays in sprint
// history; this DB is meant to be reusable across projects on a stack.
package gotchas

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite"

	"tgate/internal/llm"
)

// MaxPerPlan is the retrieval cap from the component design: at most 20
// gotchas flow into one sprint file.
const MaxPerPlan = 20

type Gotcha struct {
	ID        int64
	TechStack string
	What      string
	Why       string
	Source    string
	Sprint    string
	CreatedAt time.Time
}

type DB struct {
	sql *sql.DB
}

// Open opens (and migrates) the gotchas database. ":memory:" is supported for
// tests. The parent directory is created when needed.
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, fmt.Errorf("gotchas: empty database path")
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
		// Each pooled connection would get a private in-memory database;
		// pin the pool to one connection so the schema is visible everywhere.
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

const schema = `
CREATE TABLE IF NOT EXISTS gotchas (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  tech_stack   TEXT NOT NULL,
  normalized   TEXT NOT NULL,
  what         TEXT NOT NULL,
  why          TEXT NOT NULL,
  source       TEXT NOT NULL DEFAULT '',
  sprint       TEXT NOT NULL DEFAULT '',
  created_at   TEXT NOT NULL,
  UNIQUE(tech_stack, normalized)
);
CREATE INDEX IF NOT EXISTS gotchas_stack ON gotchas(tech_stack);
`

// Add inserts a gotcha, deduplicating on (tech_stack, Normalize(what)).
// inserted is false when an equivalent gotcha already existed; id is the
// existing row's id in that case.
func (d *DB) Add(ctx context.Context, g Gotcha) (id int64, inserted bool, err error) {
	g.TechStack = strings.TrimSpace(g.TechStack)
	g.What = strings.TrimSpace(g.What)
	g.Why = strings.TrimSpace(g.Why)
	if g.TechStack == "" {
		return 0, false, fmt.Errorf("gotchas: tech_stack is required")
	}
	if g.What == "" {
		return 0, false, fmt.Errorf("gotchas: what is required")
	}
	norm := Normalize(g.What)
	if g.CreatedAt.IsZero() {
		g.CreatedAt = time.Now().UTC()
	}
	res, err := d.sql.ExecContext(ctx, `
		INSERT INTO gotchas (tech_stack, normalized, what, why, source, sprint, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tech_stack, normalized) DO NOTHING`,
		g.TechStack, norm, g.What, g.Why, g.Source, g.Sprint, g.CreatedAt.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if n > 0 {
		id, err = res.LastInsertId()
		return id, err == nil, err
	}
	err = d.sql.QueryRowContext(ctx,
		`SELECT id FROM gotchas WHERE tech_stack = ? AND normalized = ?`, g.TechStack, norm).Scan(&id)
	return id, false, err
}

// Search returns gotchas for a stack ranked by keyword overlap between the
// query and what/why. The limit is capped at MaxPerPlan. An empty query
// returns the most recent gotchas.
func (d *DB) Search(ctx context.Context, techStack, query string, limit int) ([]Gotcha, error) {
	if limit <= 0 || limit > MaxPerPlan {
		limit = MaxPerPlan
	}
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, tech_stack, what, why, source, sprint, created_at
		FROM gotchas WHERE tech_stack = ? ORDER BY id DESC LIMIT 1000`, techStack)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	queryTokens := uniqueTokens(query)
	querySet := make(map[string]bool, len(queryTokens))
	for _, t := range queryTokens {
		querySet[t] = true
	}
	type scored struct {
		g     Gotcha
		score int
	}
	var all []scored
	for rows.Next() {
		var g Gotcha
		var created string
		if err := rows.Scan(&g.ID, &g.TechStack, &g.What, &g.Why, &g.Source, &g.Sprint, &created); err != nil {
			return nil, err
		}
		g.CreatedAt, _ = time.Parse(time.RFC3339, created)
		score := 0
		whatTokens := uniqueTokens(g.What)
		whyTokens := uniqueTokens(g.Why)
		for _, t := range whatTokens {
			if querySet[t] {
				score += 3
			}
		}
		for _, t := range whyTokens {
			if querySet[t] {
				score++
			}
		}
		all = append(all, scored{g: g, score: score})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(queryTokens) == 0 {
		out := make([]Gotcha, 0, limit)
		for _, s := range all {
			if len(out) >= limit {
				break
			}
			out = append(out, s.g)
		}
		return out, nil
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score > all[j].score
		}
		return all[i].g.ID > all[j].g.ID
	})
	out := make([]Gotcha, 0, limit)
	for _, s := range all {
		// At least one what-token hit (3) or two why-token hits. A single
		// incidental why-word match is noise, not retrieval.
		if s.score < 2 || len(out) >= limit {
			break
		}
		out = append(out, s.g)
	}
	return out, nil
}

// Count reports how many gotchas exist for a stack (used by tests and init).
func (d *DB) Count(ctx context.Context, techStack string) (int, error) {
	var n int
	err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM gotchas WHERE tech_stack = ?`, techStack).Scan(&n)
	return n, err
}

// Format renders gotchas for a planner prompt. It deliberately includes the
// source so a plan can be audited against the lesson that shaped it.
func Format(list []Gotcha) string {
	if len(list) == 0 {
		return "(no gotchas recorded for this stack yet)"
	}
	var b strings.Builder
	for _, g := range list {
		fmt.Fprintf(&b, "- [%s] %s", g.TechStack, g.What)
		if g.Why != "" {
			fmt.Fprintf(&b, " — %s", g.Why)
		}
		if g.Source != "" {
			fmt.Fprintf(&b, " (source: %s", g.Source)
			if g.Sprint != "" {
				fmt.Fprintf(&b, ", %s", g.Sprint)
			}
			b.WriteString(")")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Normalize is the dedup key: lowercase, punctuation stripped, whitespace
// folded. Two lessons phrased with different casing/punctuation/spacing
// dedup ("Retry on 4xx." == "retry on 4xx").
func Normalize(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

var tokenRe = regexp.MustCompile(`[a-z0-9_]+`)

var stopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true,
	"this": true, "from": true, "when": true, "into": true, "then": true,
	"than": true, "have": true, "has": true, "are": true, "was": true,
	"not": true, "but": true, "its": true, "you": true, "your": true,
	"can": true, "will": true, "must": true, "should": true, "may": true,
	"use": true, "using": true, "used": true, "a": true, "an": true,
	"of": true, "to": true, "in": true, "on": true, "or": true, "is": true,
	"it": true, "as": true, "at": true, "by": true, "be": true,
}

func uniqueTokens(s string) []string {
	raw := tokenRe.FindAllString(strings.ToLower(s), -1)
	seen := map[string]bool{}
	var out []string
	for _, t := range raw {
		t = stem(t)
		if len(t) < 3 || stopwords[t] || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// stem is the v1 retrieval concession to morphology: workers/worker and
// leaks/leak should overlap without pulling in a full stemmer.
func stem(t string) string {
	if len(t) > 4 && strings.HasSuffix(t, "s") && !strings.HasSuffix(t, "ss") {
		return t[:len(t)-1]
	}
	return t
}

// Completer is the small-model seam used for capture. *llm.Client satisfies
// it; tests use a scripted double.
type Completer interface {
	Complete(ctx context.Context, req llm.Request) (*llm.Response, error)
}

// Capture asks the summarizer to turn a failure into one durable gotcha, then
// stores it. A malformed summary is an error: the caller records it rather
// than inventing a lesson.
func (d *DB) Capture(ctx context.Context, c Completer, model, techStack, sprint, source, failure string) (*Gotcha, error) {
	if c == nil {
		return nil, fmt.Errorf("gotchas: no completer configured")
	}
	if model == "" {
		return nil, fmt.Errorf("gotchas: no capture model configured")
	}
	if len(failure) > 8000 {
		failure = failure[:8000]
	}
	resp, err := c.Complete(ctx, llm.Request{
		Model: model,
		Messages: []llm.Message{
			{Role: "system", Content: captureSystem},
			{Role: "user", Content: "Tech stack: " + techStack + "\nSprint: " + sprint + "\nFailure context:\n" + failure},
		},
		Temperature: 0,
		Seed:        1,
	})
	if err != nil {
		return nil, err
	}
	what, why := parseSummary(resp.Text)
	if what == "" {
		return nil, fmt.Errorf("gotchas: summarizer did not return a WHAT line")
	}
	g := Gotcha{
		TechStack: techStack,
		What:      what,
		Why:       why,
		Source:    source,
		Sprint:    sprint,
	}
	g.ID, _, err = d.Add(ctx, g)
	if err != nil {
		return nil, err
	}
	return &g, nil
}

const captureSystem = `You turn one harness failure into a durable, stack-scoped gotcha.
Output exactly two lines and nothing else:
WHAT: one or two sentences naming the reusable lesson
WHY: one sentence explaining the mechanism or consequence
Do not speculate beyond the failure context. Do not name a specific sprint as the lesson.`

func parseSummary(text string) (what, why string) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(strings.ToUpper(line), "WHAT:"):
			what = strings.TrimSpace(line[len("WHAT:"):])
		case strings.HasPrefix(strings.ToUpper(line), "WHY:"):
			why = strings.TrimSpace(line[len("WHY:"):])
		}
	}
	return what, why
}
