package ledger

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func mustDate(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("bad test date %q: %v", s, err)
	}
	return d
}

// buildTestLedger posts a small deterministic ledger including a
// reversal, so ReversesID is exercised.
func buildTestLedger(t *testing.T) *Ledger {
	t.Helper()
	l := New()
	d1 := mustDate(t, "2024-01-02T03:04:05Z")
	d2 := mustDate(t, "2024-01-03T04:05:06Z")
	d3 := mustDate(t, "2024-01-04T05:06:07Z")
	if err := l.Post(Transaction{
		ID:   "tx-1",
		Date: d1,
		Memo: "first",
		Postings: []Posting{
			{Account: "assets/cash", Amount: 100},
			{Account: "revenue/sales", Amount: -100},
		},
	}); err != nil {
		t.Fatalf("post tx-1: %v", err)
	}
	if err := l.Post(Transaction{
		ID:   "tx-2",
		Date: d2,
		Memo: "second",
		Postings: []Posting{
			{Account: "assets/cash", Amount: -30},
			{Account: "expenses/food", Amount: 30},
		},
	}); err != nil {
		t.Fatalf("post tx-2: %v", err)
	}
	if _, err := l.Reverse("tx-1", d3); err != nil {
		t.Fatalf("reverse tx-1: %v", err)
	}
	return l
}

func TestWriteJSONDeterministic(t *testing.T) {
	l := buildTestLedger(t)
	var b1, b2 bytes.Buffer
	if err := l.WriteJSON(&b1); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := l.WriteJSON(&b2); err != nil {
		t.Fatalf("second write: %v", err)
	}
	if !bytes.Equal(b1.Bytes(), b2.Bytes()) {
		t.Fatalf("writes not byte-identical:\n%s\n---\n%s", b1.String(), b2.String())
	}
	if !bytes.HasSuffix(b1.Bytes(), []byte("\n")) {
		t.Fatalf("output missing trailing newline")
	}
}

func TestReadJSONRoundTrip(t *testing.T) {
	src := buildTestLedger(t)
	var buf bytes.Buffer
	if err := src.WriteJSON(&buf); err != nil {
		t.Fatalf("write: %v", err)
	}
	dst := New()
	if err := dst.ReadJSON(&buf); err != nil {
		t.Fatalf("read: %v", err)
	}

	// Balances for every account.
	accounts := []string{"assets/cash", "revenue/sales", "expenses/food"}
	for _, a := range accounts {
		if got, want := dst.Balance(a), src.Balance(a); got != want {
			t.Errorf("Balance(%q) = %d, want %d", a, got, want)
		}
	}

	// Transaction IDs in order.
	srcTxs := src.Transactions()
	dstTxs := dst.Transactions()
	if len(dstTxs) != len(srcTxs) {
		t.Fatalf("len(transactions) = %d, want %d", len(dstTxs), len(srcTxs))
	}
	for i := range srcTxs {
		if dstTxs[i].ID != srcTxs[i].ID {
			t.Errorf("tx[%d].ID = %q, want %q", i, dstTxs[i].ID, srcTxs[i].ID)
		}
		if dstTxs[i].ReversesID != srcTxs[i].ReversesID {
			t.Errorf("tx[%d].ReversesID = %q, want %q", i, dstTxs[i].ReversesID, srcTxs[i].ReversesID)
		}
	}

	// Statement window.
	from := mustDate(t, "2024-01-03T00:00:00Z")
	to := mustDate(t, "2024-01-05T00:00:00Z")
	s1, err := src.Statement("assets/cash", from, to)
	if err != nil {
		t.Fatalf("src statement: %v", err)
	}
	s2, err := dst.Statement("assets/cash", from, to)
	if err != nil {
		t.Fatalf("dst statement: %v", err)
	}
	if s1.Opening != s2.Opening || s1.Closing != s2.Closing {
		t.Errorf("statement opening/closing = %d/%d, want %d/%d",
			s2.Opening, s2.Closing, s1.Opening, s1.Closing)
	}
	if len(s1.Lines) != len(s2.Lines) {
		t.Fatalf("statement lines = %d, want %d", len(s2.Lines), len(s1.Lines))
	}
	for i := range s1.Lines {
		if s2.Lines[i].TransactionID != s1.Lines[i].TransactionID ||
			s2.Lines[i].Amount != s1.Lines[i].Amount ||
			s2.Lines[i].Memo != s1.Lines[i].Memo ||
			!s2.Lines[i].Date.Equal(s1.Lines[i].Date) {
			t.Errorf("statement line %d = %+v, want %+v", i, s2.Lines[i], s1.Lines[i])
		}
	}
}

func TestReadJSONIdempotency(t *testing.T) {
	src := buildTestLedger(t)
	var buf bytes.Buffer
	if err := src.WriteJSON(&buf); err != nil {
		t.Fatalf("write: %v", err)
	}
	dst := New()
	if err := dst.ReadJSON(&buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	restored := dst.Transactions()[0]

	// Identical content re-posts as a no-op.
	if err := dst.Post(restored); err != nil {
		t.Fatalf("re-post identical: got %v, want nil", err)
	}
	if n := len(dst.Transactions()); n != len(src.Transactions()) {
		t.Fatalf("transaction count after idempotent re-post = %d, want %d", n, len(src.Transactions()))
	}

	// Differing content conflicts.
	changed := restored
	changed.Memo = "tampered"
	if err := dst.Post(changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("re-post differing: got %v, want ErrConflict", err)
	}
}

func TestReadJSONRejects(t *testing.T) {
	cases := []struct {
		name string
		doc  string
	}{
		{"truncated json", `{"transactions":[{"id":"a","date":"2024-01-01T00:00:00Z","postings":[{"account":"x","amount":1`},
		{"wrong type", `{"transactions":[{"id":"a","date":"2024-01-01T00:00:00Z","postings":[{"account":"x","amount":"one"},{"account":"y","amount":-1}]}`},
		{"empty input", ``},
		{"unbalanced", `{"transactions":[{"id":"a","date":"2024-01-01T00:00:00Z","postings":[{"account":"x","amount":1},{"account":"y","amount":-2}]}`},
		{"duplicate ids", `{"transactions":[{"id":"a","date":"2024-01-01T00:00:00Z","postings":[{"account":"x","amount":1},{"account":"y","amount":-1}],"memo":"one"},{"id":"a","date":"2024-01-01T00:00:00Z","postings":[{"account":"x","amount":2},{"account":"y","amount":-2}],"memo":"two"}`},
		{"zero amount", `{"transactions":[{"id":"a","date":"2024-01-01T00:00:00Z","postings":[{"account":"x","amount":0},{"account":"y","amount":0}]}`},
		{"empty account", `{"transactions":[{"id":"a","date":"2024-01-01T00:00:00Z","postings":[{"account":"","amount":1},{"account":"y","amount":-1}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := New()
			if err := l.ReadJSON(strings.NewReader(tc.doc)); err == nil {
				t.Fatalf("ReadJSON(%q) = nil, want error", tc.doc)
			}
			if n := len(l.Transactions()); n != 0 {
				t.Fatalf("ledger changed: %d transactions", n)
			}
		})
	}
}
