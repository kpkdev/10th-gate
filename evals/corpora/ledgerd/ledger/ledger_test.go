package ledger

import (
	"errors"
	"testing"
	"time"
)

func validTx(id string, date time.Time) Transaction {
	return Transaction{
		ID:   id,
		Date: date,
		Memo: "memo " + id,
		Postings: []Posting{
			{Account: "assets:cash", Amount: 100},
			{Account: "revenue:fees", Amount: -100},
		},
	}
}

func TestPostValidation(t *testing.T) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name    string
		tx      Transaction
		wantErr error
	}{
		{
			name:    "empty ID",
			tx:      Transaction{ID: "", Date: base, Postings: []Posting{{"a", 1}, {"b", -1}}},
			wantErr: errors.New("ledger: transaction ID must not be empty"),
		},
		{
			name:    "one posting",
			tx:      Transaction{ID: "t1", Date: base, Postings: []Posting{{"a", 0}}},
			wantErr: errors.New("ledger: transaction must have at least two postings"),
		},
		{
			name:    "empty account",
			tx:      Transaction{ID: "t1", Date: base, Postings: []Posting{{"", 1}, {"b", -1}}},
			wantErr: errors.New("ledger: posting account must not be empty"),
		},
		{
			name:    "whitespace account",
			tx:      Transaction{ID: "t1", Date: base, Postings: []Posting{{"   ", 1}, {"b", -1}}},
			wantErr: errors.New("ledger: posting account must not be empty"),
		},
		{
			name:    "zero amount",
			tx:      Transaction{ID: "t1", Date: base, Postings: []Posting{{"a", 0}, {"b", 0}}},
			wantErr: errors.New(`ledger: posting amount must not be zero for account "a"`),
		},
		{
			name:    "non-zero sum",
			tx:      Transaction{ID: "t1", Date: base, Postings: []Posting{{"a", 1}, {"b", -2}}},
			wantErr: errors.New("ledger: postings must sum to zero, got -1"),
		},
		{
			name:    "valid minimal",
			tx:      Transaction{ID: "t1", Date: base, Postings: []Posting{{"a", 5}, {"b", -5}}},
			wantErr: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := New()
			err := l.Post(tc.tx)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("Post() error = %v, want nil", err)
				}
				if got := len(l.Transactions()); got != 1 {
					t.Fatalf("Transactions() length = %d, want 1", got)
				}
				return
			}
			if err.Error() != tc.wantErr.Error() {
				t.Fatalf("Post() error = %v, want %v", err, tc.wantErr)
			}
			if got := len(l.Transactions()); got != 0 {
				t.Fatalf("Transactions() length = %d, want 0 after failed Post", got)
			}
		})
	}
}

func TestIdempotency(t *testing.T) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("identical re-post", func(t *testing.T) {
		l := New()
		if err := l.Post(validTx("t1", base)); err != nil {
			t.Fatalf("first Post() error = %v, want nil", err)
		}
		if err := l.Post(validTx("t1", base)); err != nil {
			t.Fatalf("second Post() error = %v, want nil (idempotent)", err)
		}
		if got := len(l.Transactions()); got != 1 {
			t.Fatalf("Transactions() length = %d, want 1", got)
		}
		if got := l.Balance("assets:cash"); got != 100 {
			t.Fatalf("Balance(assets:cash) = %d, want 100", got)
		}
	})

	t.Run("different memo", func(t *testing.T) {
		l := New()
		if err := l.Post(validTx("t1", base)); err != nil {
			t.Fatalf("first Post() error = %v, want nil", err)
		}
		tx := validTx("t1", base)
		tx.Memo = "different"
		if err := l.Post(tx); !errors.Is(err, ErrConflict) {
			t.Fatalf("second Post() error = %v, want ErrConflict", err)
		}
		if got := len(l.Transactions()); got != 1 {
			t.Fatalf("Transactions() length = %d, want 1", got)
		}
	})

	t.Run("different date", func(t *testing.T) {
		l := New()
		if err := l.Post(validTx("t1", base)); err != nil {
			t.Fatalf("first Post() error = %v, want nil", err)
		}
		tx := validTx("t1", base)
		tx.Date = base.Add(1 * time.Hour)
		if err := l.Post(tx); !errors.Is(err, ErrConflict) {
			t.Fatalf("second Post() error = %v, want ErrConflict", err)
		}
		if got := len(l.Transactions()); got != 1 {
			t.Fatalf("Transactions() length = %d, want 1", got)
		}
	})

	t.Run("different amount", func(t *testing.T) {
		l := New()
		if err := l.Post(validTx("t1", base)); err != nil {
			t.Fatalf("first Post() error = %v, want nil", err)
		}
		tx := validTx("t1", base)
		tx.Postings[0].Amount = 200
		tx.Postings[1].Amount = -200
		if err := l.Post(tx); !errors.Is(err, ErrConflict) {
			t.Fatalf("second Post() error = %v, want ErrConflict", err)
		}
		if got := len(l.Transactions()); got != 1 {
			t.Fatalf("Transactions() length = %d, want 1", got)
		}
	})

	t.Run("reordered postings", func(t *testing.T) {
		l := New()
		if err := l.Post(validTx("t1", base)); err != nil {
			t.Fatalf("first Post() error = %v, want nil", err)
		}
		tx := validTx("t1", base)
		tx.Postings[0], tx.Postings[1] = tx.Postings[1], tx.Postings[0]
		if err := l.Post(tx); !errors.Is(err, ErrConflict) {
			t.Fatalf("second Post() error = %v, want ErrConflict", err)
		}
		if got := len(l.Transactions()); got != 1 {
			t.Fatalf("Transactions() length = %d, want 1", got)
		}
	})

	t.Run("re-post a reversal", func(t *testing.T) {
		l := New()
		if err := l.Post(validTx("t1", base)); err != nil {
			t.Fatalf("Post(t1) error = %v, want nil", err)
		}
		rev, err := l.Reverse("t1", base)
		if err != nil {
			t.Fatalf("Reverse(t1) error = %v, want nil", err)
		}
		manual := Transaction{
			ID:         "t1-rev",
			Date:       base,
			Memo:       "reversal of t1",
			ReversesID: "t1",
			Postings: []Posting{
				{Account: "assets:cash", Amount: -100},
				{Account: "revenue:fees", Amount: 100},
			},
		}
		// The manual transaction must be byte-for-byte identical to the
		// one produced by Reverse.
		if manual.ID != rev.ID {
			t.Fatalf("manual.ID = %q, want %q", manual.ID, rev.ID)
		}
		if !manual.Date.Equal(rev.Date) {
			t.Fatalf("manual.Date = %v, want %v", manual.Date, rev.Date)
		}
		if manual.Memo != rev.Memo {
			t.Fatalf("manual.Memo = %q, want %q", manual.Memo, rev.Memo)
		}
		if manual.ReversesID != rev.ReversesID {
			t.Fatalf("manual.ReversesID = %q, want %q", manual.ReversesID, rev.ReversesID)
		}
		if len(manual.Postings) != len(rev.Postings) {
			t.Fatalf("manual.Postings length = %d, want %d", len(manual.Postings), len(rev.Postings))
		}
		for i := range manual.Postings {
			if manual.Postings[i] != rev.Postings[i] {
				t.Fatalf("manual.Postings[%d] = %+v, want %+v", i, manual.Postings[i], rev.Postings[i])
			}
		}
		if err := l.Post(manual); err != nil {
			t.Fatalf("Post(t1-rev) error = %v, want nil (idempotent)", err)
		}
		if got := len(l.Transactions()); got != 2 {
			t.Fatalf("Transactions() length = %d, want 2", got)
		}
	})
}

func TestReverse(t *testing.T) {
	d1 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	d3 := time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC)

	t.Run("basic reversal", func(t *testing.T) {
		l := New()
		if err := l.Post(validTx("t1", d1)); err != nil {
			t.Fatalf("Post(t1) error = %v, want nil", err)
		}
		rev, err := l.Reverse("t1", d2)
		if err != nil {
			t.Fatalf("Reverse(t1) error = %v, want nil", err)
		}
		if rev.ID != "t1-rev" {
			t.Errorf("rev.ID = %q, want %q", rev.ID, "t1-rev")
		}
		if !rev.Date.Equal(d2) {
			t.Errorf("rev.Date = %v, want %v", rev.Date, d2)
		}
		if rev.Memo != "reversal of t1" {
			t.Errorf("rev.Memo = %q, want %q", rev.Memo, "reversal of t1")
		}
		if rev.ReversesID != "t1" {
			t.Errorf("rev.ReversesID = %q, want %q", rev.ReversesID, "t1")
		}
		wantPostings := []Posting{
			{Account: "assets:cash", Amount: -100},
			{Account: "revenue:fees", Amount: 100},
		}
		if len(rev.Postings) != len(wantPostings) {
			t.Fatalf("rev.Postings length = %d, want %d", len(rev.Postings), len(wantPostings))
		}
		for i, want := range wantPostings {
			if rev.Postings[i] != want {
				t.Errorf("rev.Postings[%d] = %+v, want %+v", i, rev.Postings[i], want)
			}
		}
		if got := l.Balance("assets:cash"); got != 0 {
			t.Errorf("Balance(assets:cash) = %d, want 0", got)
		}
		if got := l.Balance("revenue:fees"); got != 0 {
			t.Errorf("Balance(revenue:fees) = %d, want 0", got)
		}
		if got := len(l.Transactions()); got != 2 {
			t.Errorf("Transactions() length = %d, want 2", got)
		}
	})

	t.Run("idempotent reversal", func(t *testing.T) {
		l := New()
		if err := l.Post(validTx("t1", d1)); err != nil {
			t.Fatalf("Post(t1) error = %v, want nil", err)
		}
		first, err := l.Reverse("t1", d2)
		if err != nil {
			t.Fatalf("first Reverse(t1) error = %v, want nil", err)
		}
		second, err := l.Reverse("t1", d3)
		if err != nil {
			t.Fatalf("second Reverse(t1) error = %v, want nil", err)
		}
		if second.ID != first.ID {
			t.Errorf("second.ID = %q, want %q", second.ID, first.ID)
		}
		if !second.Date.Equal(first.Date) {
			t.Errorf("second.Date = %v, want %v", second.Date, first.Date)
		}
		if second.Memo != first.Memo {
			t.Errorf("second.Memo = %q, want %q", second.Memo, first.Memo)
		}
		if second.ReversesID != first.ReversesID {
			t.Errorf("second.ReversesID = %q, want %q", second.ReversesID, first.ReversesID)
		}
		if len(second.Postings) != len(first.Postings) {
			t.Fatalf("second.Postings length = %d, want %d", len(second.Postings), len(first.Postings))
		}
		for i := range second.Postings {
			if second.Postings[i] != first.Postings[i] {
				t.Errorf("second.Postings[%d] = %+v, want %+v", i, second.Postings[i], first.Postings[i])
			}
		}
		if got := len(l.Transactions()); got != 2 {
			t.Errorf("Transactions() length = %d, want 2", got)
		}
	})

	t.Run("unknown ID", func(t *testing.T) {
		l := New()
		if _, err := l.Reverse("nonexistent", d1); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Reverse(nonexistent) error = %v, want ErrNotFound", err)
		}
	})

	t.Run("ordering", func(t *testing.T) {
		l := New()
		if err := l.Post(validTx("a", d1)); err != nil {
			t.Fatalf("Post(a) error = %v, want nil", err)
		}
		if err := l.Post(validTx("b", d2)); err != nil {
			t.Fatalf("Post(b) error = %v, want nil", err)
		}
		if _, err := l.Reverse("a", d2); err != nil {
			t.Fatalf("Reverse(a) error = %v, want nil", err)
		}
		got := l.Transactions()
		if len(got) != 3 {
			t.Fatalf("Transactions() length = %d, want 3", len(got))
		}
		wantIDs := []string{"a", "a-rev", "b"}
		for i, want := range wantIDs {
			if got[i].ID != want {
				t.Errorf("Transactions()[%d].ID = %q, want %q", i, got[i].ID, want)
			}
		}
	})
}

func TestStatement(t *testing.T) {
	d0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	d1 := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC)
	d3 := time.Date(2024, 1, 4, 0, 0, 0, 0, time.UTC)

	postCash := func(l *Ledger, id string, date time.Time, amount Amount) {
		tx := Transaction{
			ID:   id,
			Date: date,
			Memo: "memo " + id,
			Postings: []Posting{
				{Account: "assets:cash", Amount: amount},
				{Account: "revenue:fees", Amount: -amount},
			},
		}
		if err := l.Post(tx); err != nil {
			t.Fatalf("Post(%s) error = %v, want nil", id, err)
		}
	}

	t.Run("basic window", func(t *testing.T) {
		l := New()
		postCash(l, "t0", d0, 50)
		postCash(l, "t1", d1, 100)
		postCash(l, "t2", d2, -30)
		postCash(l, "t3", d3, 20)

		st, err := l.Statement("assets:cash", d1, d3)
		if err != nil {
			t.Fatalf("Statement() error = %v, want nil", err)
		}
		if st.Opening != 50 {
			t.Errorf("Opening = %d, want 50", st.Opening)
		}
		if st.Closing != 120 {
			t.Errorf("Closing = %d, want 120", st.Closing)
		}
		if len(st.Lines) != 2 {
			t.Fatalf("Lines length = %d, want 2", len(st.Lines))
		}
		if st.Lines[0].TransactionID != "t1" || st.Lines[0].Amount != 100 {
			t.Errorf("Lines[0] = %+v, want t1 +100", st.Lines[0])
		}
		if st.Lines[1].TransactionID != "t2" || st.Lines[1].Amount != -30 {
			t.Errorf("Lines[1] = %+v, want t2 -30", st.Lines[1])
		}
	})

	t.Run("multi-posting transaction not double-counted", func(t *testing.T) {
		l := New()
		// t0 is before the window and touches assets:cash twice.
		if err := l.Post(Transaction{
			ID:   "t0",
			Date: d0,
			Memo: "memo t0",
			Postings: []Posting{
				{Account: "assets:cash", Amount: 30},
				{Account: "assets:cash", Amount: 20},
				{Account: "revenue:fees", Amount: -50},
			},
		}); err != nil {
			t.Fatalf("Post(t0) error = %v, want nil", err)
		}
		postCash(l, "t1", d1, 100)
		st, err := l.Statement("assets:cash", d1, d3)
		if err != nil {
			t.Fatalf("Statement() error = %v, want nil", err)
		}
		if st.Opening != 50 {
			t.Errorf("Opening = %d, want 50 (net of t0's two postings)", st.Opening)
		}
		if st.Closing != 150 {
			t.Errorf("Closing = %d, want 150 (50 + 100)", st.Closing)
		}
		if len(st.Lines) != 1 || st.Lines[0].TransactionID != "t1" {
			t.Fatalf("Lines = %+v, want [t1]", st.Lines)
		}
	})

	t.Run("from inclusive", func(t *testing.T) {
		l := New()
		postCash(l, "t1", d1, 100)
		st, err := l.Statement("assets:cash", d1, d3)
		if err != nil {
			t.Fatalf("Statement() error = %v, want nil", err)
		}
		if len(st.Lines) != 1 || st.Lines[0].TransactionID != "t1" {
			t.Fatalf("Lines = %+v, want [t1]", st.Lines)
		}
	})

	t.Run("to exclusive", func(t *testing.T) {
		l := New()
		postCash(l, "t3", d3, 20)
		st, err := l.Statement("assets:cash", d1, d3)
		if err != nil {
			t.Fatalf("Statement() error = %v, want nil", err)
		}
		if len(st.Lines) != 0 {
			t.Fatalf("Lines = %+v, want empty (t3 at to is excluded)", st.Lines)
		}
	})

	t.Run("equal dates tie-break by ID", func(t *testing.T) {
		l := New()
		postCash(l, "z", d1, 10)
		postCash(l, "a", d1, 20)
		st, err := l.Statement("assets:cash", d1, d3)
		if err != nil {
			t.Fatalf("Statement() error = %v, want nil", err)
		}
		if len(st.Lines) != 2 {
			t.Fatalf("Lines length = %d, want 2", len(st.Lines))
		}
		if st.Lines[0].TransactionID != "a" || st.Lines[1].TransactionID != "z" {
			t.Errorf("Lines IDs = [%s, %s], want [a, z]", st.Lines[0].TransactionID, st.Lines[1].TransactionID)
		}
	})

	t.Run("unknown account", func(t *testing.T) {
		l := New()
		postCash(l, "t1", d1, 100)
		if _, err := l.Statement("never:seen", d1, d3); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Statement(never:seen) error = %v, want ErrNotFound", err)
		}
	})

	t.Run("lines is a copy", func(t *testing.T) {
		l := New()
		postCash(l, "t1", d1, 100)
		st1, err := l.Statement("assets:cash", d1, d3)
		if err != nil {
			t.Fatalf("first Statement() error = %v, want nil", err)
		}
		st1.Lines[0].Amount = 999
		st2, err := l.Statement("assets:cash", d1, d3)
		if err != nil {
			t.Fatalf("second Statement() error = %v, want nil", err)
		}
		if st2.Lines[0].Amount != 100 {
			t.Errorf("second Statement Lines[0].Amount = %d, want 100 (unaffected by mutation)", st2.Lines[0].Amount)
		}
	})
}

func TestPostFailureLeavesLedgerUnchanged(t *testing.T) {
	l := New()
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := l.Post(validTx("t1", base)); err != nil {
		t.Fatalf("Post() error = %v, want nil", err)
	}
	bad := validTx("t2", base)
	bad.Postings[0].Amount = 50 // breaks the zero-sum invariant
	if err := l.Post(bad); err == nil {
		t.Fatal("Post() error = nil, want non-zero-sum error")
	}
	if got := len(l.Transactions()); got != 1 {
		t.Fatalf("Transactions() length = %d, want 1", got)
	}
	if got := l.Balance("assets:cash"); got != 100 {
		t.Fatalf("Balance(assets:cash) = %d, want 100", got)
	}
	if got := l.Balance("revenue:fees"); got != -100 {
		t.Fatalf("Balance(revenue:fees) = %d, want -100", got)
	}
}

func TestBalance(t *testing.T) {
	l := New()
	d1 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)

	txs := []Transaction{
		{
			ID:   "t1",
			Date: d1,
			Postings: []Posting{
				{Account: "assets:cash", Amount: 100},
				{Account: "revenue:fees", Amount: -100},
			},
		},
		{
			ID:   "t2",
			Date: d2,
			Postings: []Posting{
				{Account: "expenses:rent", Amount: 30},
				{Account: "assets:cash", Amount: -30},
			},
		},
		{
			ID:   "t3",
			Date: d2,
			Postings: []Posting{
				{Account: "assets:cash", Amount: 10},
				{Account: "revenue:fees", Amount: -10},
			},
		},
	}
	for _, tx := range txs {
		if err := l.Post(tx); err != nil {
			t.Fatalf("Post(%s) error = %v, want nil", tx.ID, err)
		}
	}

	cases := []struct {
		account string
		want    Amount
	}{
		{"assets:cash", 80},
		{"revenue:fees", -110},
		{"expenses:rent", 30},
		{"assets:bank", 0},
	}
	for _, tc := range cases {
		if got := l.Balance(tc.account); got != tc.want {
			t.Errorf("Balance(%s) = %d, want %d", tc.account, got, tc.want)
		}
	}
}

func TestTransactionsOrdering(t *testing.T) {
	l := New()
	d1 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)

	// Insert out of order; two share d2 and must be ordered by ID.
	if err := l.Post(validTx("c", d2)); err != nil {
		t.Fatalf("Post(c) error = %v", err)
	}
	if err := l.Post(validTx("a", d1)); err != nil {
		t.Fatalf("Post(a) error = %v", err)
	}
	if err := l.Post(validTx("b", d2)); err != nil {
		t.Fatalf("Post(b) error = %v", err)
	}

	got := l.Transactions()
	if len(got) != 3 {
		t.Fatalf("Transactions() length = %d, want 3", len(got))
	}
	wantIDs := []string{"a", "b", "c"}
	for i, want := range wantIDs {
		if got[i].ID != want {
			t.Errorf("Transactions()[%d].ID = %q, want %q", i, got[i].ID, want)
		}
	}
}

func TestStoredImmutability(t *testing.T) {
	l := New()
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

	tx := validTx("t1", base)
	if err := l.Post(tx); err != nil {
		t.Fatalf("Post() error = %v, want nil", err)
	}

	// Mutate the caller's transaction and its postings slice.
	tx.Memo = "mutated"
	tx.Date = base.Add(24 * time.Hour)
	tx.Postings[0].Amount = 999
	tx.Postings = append(tx.Postings, Posting{Account: "assets:cash", Amount: -999})

	if got := l.Balance("assets:cash"); got != 100 {
		t.Errorf("Balance(assets:cash) after caller mutation = %d, want 100", got)
	}
	got := l.Transactions()
	if len(got) != 1 {
		t.Fatalf("Transactions() length = %d, want 1", len(got))
	}
	if got[0].Memo != "memo t1" {
		t.Errorf("Transactions()[0].Memo = %q, want %q", got[0].Memo, "memo t1")
	}
	if !got[0].Date.Equal(base) {
		t.Errorf("Transactions()[0].Date = %v, want %v", got[0].Date, base)
	}
	if len(got[0].Postings) != 2 {
		t.Fatalf("Transactions()[0].Postings length = %d, want 2", len(got[0].Postings))
	}
	if got[0].Postings[0].Amount != 100 {
		t.Errorf("Transactions()[0].Postings[0].Amount = %d, want 100", got[0].Postings[0].Amount)
	}

	// Mutate the snapshot returned by Transactions().
	got[0].Memo = "mutated snapshot"
	got[0].Date = base.Add(48 * time.Hour)
	got[0].Postings[0].Amount = -42
	got[0].Postings = append(got[0].Postings, Posting{Account: "assets:cash", Amount: 42})

	if got2 := l.Transactions(); got2[0].Memo != "memo t1" || !got2[0].Date.Equal(base) || len(got2[0].Postings) != 2 || got2[0].Postings[0].Amount != 100 {
		t.Errorf("ledger state changed after snapshot mutation: %+v", got2[0])
	}
	if b := l.Balance("assets:cash"); b != 100 {
		t.Errorf("Balance(assets:cash) after snapshot mutation = %d, want 100", b)
	}
}
