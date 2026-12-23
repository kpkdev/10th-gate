package state

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Log is the append-only event log for one sprint. Sequence numbers are
// assigned at append time and resumed on Open by replaying the file.
type Log struct {
	path string
	mu   sync.Mutex
	seq  int
	// TornTail records that the file ended in a partial (unterminated and
	// unparseable) line. Readers tolerate it; appenders refuse to write
	// after it, because appending would bury the corruption mid-file.
	TornTail bool
}

// Open resumes an existing log (replayed for the next sequence number) or
// prepares a fresh one; the file is created lazily on first Append.
func Open(path string) (*Log, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Log{path: path}, nil
		}
		return nil, err
	}
	defer f.Close()
	events, torn, err := ScanTolerant(f)
	if err != nil {
		return nil, err
	}
	l := &Log{path: path, TornTail: torn}
	if n := len(events); n > 0 {
		l.seq = events[n-1].Seq
	}
	return l, nil
}

// Append writes one event with a single write and an fsync before returning.
// The event is durable before the pipeline proceeds to the next transition.
func (l *Log) Append(typ EventType, phase int, role string, data any) (Event, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if typ == "" {
		return Event{}, fmt.Errorf("state: empty event type")
	}
	if l.TornTail {
		return Event{}, fmt.Errorf("state: %s ends in a torn event line; refusing to append (inspect the log before resuming)", l.path)
	}
	var raw json.RawMessage
	if data != nil {
		blob, err := json.Marshal(data)
		if err != nil {
			return Event{}, err
		}
		raw = blob
	}
	ev := Event{Seq: l.seq + 1, TS: time.Now().UTC(), Type: typ, Phase: phase, Role: role, Data: raw}
	line, err := json.Marshal(ev)
	if err != nil {
		return Event{}, err
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return Event{}, err
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return Event{}, err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return Event{}, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return Event{}, err
	}
	if err := f.Close(); err != nil {
		return Event{}, err
	}
	l.seq++
	return ev, nil
}

// Scan reads a full event log from any reader. One JSON event per line.
// A trailing partial line is an error here; ScanTolerant is the reader used
// by the CLI and by Open.
func Scan(r io.Reader) ([]Event, error) {
	events, _, err := ScanTolerant(r)
	if err != nil {
		return nil, err
	}
	return events, nil
}

// ScanTolerant reads a full event log and reports whether the final line was
// a torn 0.2-style append (unterminated and unparseable). Torn tails are
// surfaced, never silently rewritten.
func ScanTolerant(r io.Reader) ([]Event, bool, error) {
	blob, err := io.ReadAll(io.LimitReader(r, 256<<20))
	if err != nil {
		return nil, false, err
	}
	if len(blob) == 0 {
		return nil, false, nil
	}
	endsClean := bytes.HasSuffix(blob, []byte("\n"))
	lines := strings.Split(string(blob), "\n")
	// A clean file ends with "\n", producing one empty trailing element.
	if endsClean {
		lines = lines[:len(lines)-1]
	}
	var events []Event
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			lastLine := i == len(lines)-1
			if lastLine && !endsClean {
				return events, true, nil
			}
			return nil, false, fmt.Errorf("state: corrupt event line %d: %w", i+1, err)
		}
		events = append(events, ev)
	}
	return events, false, nil
}

// StageData is the payload of a Stage event.
type StageData struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Kind    string `json:"kind,omitempty"` // initial | fix | confirm
	Attempt int    `json:"attempt,omitempty"`
}

// DerivedState is the replayed current state. Never stored: derived.
type DerivedState struct {
	Events       int
	SprintStart  bool
	SprintEnd    bool
	Phase        int
	PhaseActive  bool
	PhaseDone    bool
	Stage        string
	StageKind    string
	Attempts     int // fix cycles entered in this phase
	LastVerdict  string
	Chunks       int
	GateFailures int
}

// Derive reconstructs the current state from the log. It is the resume
// mechanism: the pipeline asks "where was I?" and gets a deterministic
// answer, not a stored checkpoint.
func Derive(events []Event) DerivedState {
	var d DerivedState
	for _, ev := range events {
		d.Events++
		switch ev.Type {
		case SprintStart:
			d.SprintStart = true
		case SprintEnd:
			d.SprintEnd = true
		case PhaseStart:
			d.Phase = ev.Phase
			d.PhaseActive = true
			d.PhaseDone = false
			d.Stage = ""
			d.StageKind = ""
			d.Attempts = 0
			d.LastVerdict = ""
			d.Chunks = 0
			d.GateFailures = 0
		case PhaseEnd:
			d.PhaseDone = true
			d.PhaseActive = false
		case Stage:
			var sd StageData
			if json.Unmarshal(ev.Data, &sd) == nil && sd.To != "" {
				d.Stage = sd.To
				d.StageKind = sd.Kind
				if sd.To == "FIX_B" {
					d.Attempts++
				}
			}
		case ToolCall:
			var tc struct {
				Tool string `json:"tool"`
			}
			if json.Unmarshal(ev.Data, &tc) == nil && ev.Role == "executor" && (tc.Tool == "write" || tc.Tool == "edit") {
				d.Chunks++
			}
		case GateResult:
			var gr struct {
				Passed bool `json:"passed"`
			}
			if json.Unmarshal(ev.Data, &gr) == nil && !gr.Passed {
				d.GateFailures++
			}
		case Verdict:
			var v struct {
				Result string `json:"result"`
			}
			if json.Unmarshal(ev.Data, &v) == nil {
				d.LastVerdict = v.Result
			}
		case Decision:
			var dec struct {
				Decision string `json:"decision"`
			}
			if json.Unmarshal(ev.Data, &dec) == nil {
				// Keep in lockstep with pipeline.applyDecision: retry after
				// exhaustion resumes the fix loop (FIX_B), not a fresh review.
				if dec.Decision == "accept" {
					d.Attempts = 0
					d.Stage = "PLANNING"
					d.StageKind = ""
				} else if dec.Decision == "retry" && d.Stage == "GATE_EXHAUSTED" {
					d.Attempts = 0
					d.Stage = "FIX_B"
					d.StageKind = "retry"
				}
			}
		}
	}
	return d
}
