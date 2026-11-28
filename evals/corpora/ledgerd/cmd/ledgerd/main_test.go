package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"example.com/ledgerd/ledger"
)

func mustDate(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("bad test date %q: %v", s, err)
	}
	return d
}

func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	return p
}

const validTx = `{"id":"tx-1","date":"2024-01-02T03:04:05Z","memo":"first","postings":[{"account":"assets/cash","amount":100},{"account":"revenue/sales","amount":-100}]}`

func TestRunPost(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		p := writeTempFile(t, "tx.json", validTx)
		var out, errb bytes.Buffer
		rc := run([]string{"post", p}, &out, &errb)
		if rc != 0 {
			t.Fatalf("rc = %d, want 0; stderr: %s", rc, errb.String())
		}
		if got, want := out.String(), "posted tx-1\n"; got != want {
			t.Fatalf("stdout = %q, want %q", got, want)
		}
		if errb.Len() != 0 {
			t.Fatalf("stderr = %q, want empty", errb.String())
		}
	})

	t.Run("malformed json", func(t *testing.T) {
		p := writeTempFile(t, "bad.json", `{"id":`)
		var out, errb bytes.Buffer
		rc := run([]string{"post", p}, &out, &errb)
		if rc == 0 {
			t.Fatalf("rc = 0, want non-zero")
		}
		if errb.Len() == 0 {
			t.Fatalf("stderr empty, want error message")
		}
	})

	t.Run("unbalanced", func(t *testing.T) {
		p := writeTempFile(t, "unbal.json", `{"id":"tx-2","date":"2024-01-02T03:04:05Z","postings":[{"account":"a","amount":1},{"account":"b","amount":-2}]}`)
		var out, errb bytes.Buffer
		rc := run([]string{"post", p}, &out, &errb)
		if rc == 0 {
			t.Fatalf("rc = 0, want non-zero")
		}
		if errb.Len() == 0 {
			t.Fatalf("stderr empty, want error message")
		}
	})

	t.Run("missing file", func(t *testing.T) {
		var out, errb bytes.Buffer
		rc := run([]string{"post", filepath.Join(t.TempDir(), "nope.json")}, &out, &errb)
		if rc == 0 {
			t.Fatalf("rc = 0, want non-zero")
		}
		if errb.Len() == 0 {
			t.Fatalf("stderr empty, want error message")
		}
	})

	t.Run("missing arg", func(t *testing.T) {
		var out, errb bytes.Buffer
		rc := run([]string{"post"}, &out, &errb)
		if rc == 0 || errb.Len() == 0 {
			t.Fatalf("rc = %d, stderr = %q; want non-zero rc and stderr", rc, errb.String())
		}
	})
}

func TestRunBalance(t *testing.T) {
	var out, errb bytes.Buffer
	rc := run([]string{"balance", "assets/cash"}, &out, &errb)
	if rc != 0 {
		t.Fatalf("rc = %d, want 0; stderr: %s", rc, errb.String())
	}
	if got, want := out.String(), "balance assets/cash 0\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if errb.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", errb.String())
	}
}

func TestRunStatement(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		l := ledger.New()
		d := mustDate(t, "2024-01-02T03:04:05Z")
		if err := l.Post(ledger.Transaction{
			ID:   "tx-1",
			Date: d,
			Memo: "first",
			Postings: []ledger.Posting{
				{Account: "assets/cash", Amount: 100},
				{Account: "revenue/sales", Amount: -100},
			},
		}); err != nil {
			t.Fatalf("post: %v", err)
		}
		from := mustDate(t, "2024-01-01T00:00:00Z")
		to := mustDate(t, "2024-02-01T00:00:00Z")
		var out, errb bytes.Buffer
		rc := statement(l, "assets/cash", from, to, &out, &errb)
		if rc != 0 {
			t.Fatalf("rc = %d, want 0; stderr: %s", rc, errb.String())
		}
		want := "statement assets/cash\nopening 0\nclosing 100\n2024-01-02T03:04:05Z tx-1 100 first\n"
		if got := out.String(); got != want {
			t.Fatalf("stdout = %q, want %q", got, want)
		}
		if errb.Len() != 0 {
			t.Fatalf("stderr = %q, want empty", errb.String())
		}
	})

	t.Run("unknown account", func(t *testing.T) {
		var out, errb bytes.Buffer
		rc := run([]string{"statement", "assets/cash", "2024-01-01T00:00:00Z", "2024-02-01T00:00:00Z"}, &out, &errb)
		if rc == 0 {
			t.Fatalf("rc = 0, want non-zero")
		}
		if got, want := errb.String(), "statement: account \"assets/cash\" not found\n"; got != want {
			t.Fatalf("stderr = %q, want %q", got, want)
		}
		if out.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", out.String())
		}
	})

	t.Run("bad from date", func(t *testing.T) {
		var out, errb bytes.Buffer
		rc := run([]string{"statement", "assets/cash", "yesterday", "2024-02-01T00:00:00Z"}, &out, &errb)
		if rc == 0 {
			t.Fatalf("rc = 0, want non-zero")
		}
		if !strings.Contains(errb.String(), "invalid from date") {
			t.Fatalf("stderr = %q, want invalid from date message", errb.String())
		}
	})

	t.Run("bad to date", func(t *testing.T) {
		var out, errb bytes.Buffer
		rc := run([]string{"statement", "assets/cash", "2024-01-01T00:00:00Z", "2024-02-01"}, &out, &errb)
		if rc == 0 {
			t.Fatalf("rc = 0, want non-zero")
		}
		if !strings.Contains(errb.String(), "invalid to date") {
			t.Fatalf("stderr = %q, want invalid to date message", errb.String())
		}
	})

	t.Run("missing args", func(t *testing.T) {
		var out, errb bytes.Buffer
		rc := run([]string{"statement", "assets/cash"}, &out, &errb)
		if rc == 0 || errb.Len() == 0 {
			t.Fatalf("rc = %d, stderr = %q; want non-zero rc and stderr", rc, errb.String())
		}
	})
}

func TestRunUnknown(t *testing.T) {
	t.Run("no args", func(t *testing.T) {
		var out, errb bytes.Buffer
		rc := run(nil, &out, &errb)
		if rc == 0 || errb.Len() == 0 {
			t.Fatalf("rc = %d, stderr = %q; want non-zero rc and stderr", rc, errb.String())
		}
	})

	t.Run("unknown subcommand", func(t *testing.T) {
		var out, errb bytes.Buffer
		rc := run([]string{"frobnicate"}, &out, &errb)
		if rc == 0 || errb.Len() == 0 {
			t.Fatalf("rc = %d, stderr = %q; want non-zero rc and stderr", rc, errb.String())
		}
	})
}

func TestPostThenBalanceWithLedgerFile(t *testing.T) {
	dir := t.TempDir()
	txPath := filepath.Join(dir, "tx.json")
	if err := os.WriteFile(txPath, []byte(validTx), 0o644); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "ledger.json")
	var out, errb bytes.Buffer
	if rc := run([]string{"post", txPath, state}, &out, &errb); rc != 0 {
		t.Fatalf("post rc=%d stderr=%s", rc, errb.String())
	}
	out.Reset()
	errb.Reset()
	if rc := run([]string{"balance", "assets/cash", state}, &out, &errb); rc != 0 {
		t.Fatalf("balance rc=%d stderr=%s", rc, errb.String())
	}
	if !strings.Contains(out.String(), "balance assets/cash 100") {
		t.Fatalf("balance output = %q", out.String())
	}
}
