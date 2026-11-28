// Package ledger implements a double-entry bookkeeping ledger.
package ledger

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Amount is a monetary amount in the ledger's base unit.
type Amount int64

// Posting is a single debit or credit within a transaction.
type Posting struct {
	Account string
	Amount  Amount
}

// Transaction is a balanced set of postings.
type Transaction struct {
	ID         string
	Date       time.Time
	Postings   []Posting
	Memo       string
	ReversesID string
}

// ErrConflict is returned by Post when a transaction with the same ID has
// already been posted with differing content.
var ErrConflict = errors.New("ledger: conflicting transaction content")

// ErrNotFound is returned by Reverse and Statement when the referenced
// transaction or account does not exist.
var ErrNotFound = errors.New("ledger: transaction or account not found")

// Ledger is an append-only double-entry ledger.
type Ledger struct {
	txs  []Transaction
	byID map[string]int
}

// New returns an empty Ledger.
func New() *Ledger {
	return &Ledger{byID: make(map[string]int)}
}

// validate checks a transaction for structural validity, returning the
// first failure in a fixed order.
func validate(tx Transaction) error {
	if tx.ID == "" {
		return errors.New("ledger: transaction ID must not be empty")
	}
	if len(tx.Postings) < 2 {
		return errors.New("ledger: transaction must have at least two postings")
	}
	for _, p := range tx.Postings {
		if strings.TrimSpace(p.Account) == "" {
			return fmt.Errorf("ledger: posting account must not be empty")
		}
	}
	for _, p := range tx.Postings {
		if p.Amount == 0 {
			return fmt.Errorf("ledger: posting amount must not be zero for account %q", p.Account)
		}
	}
	var sum Amount
	for _, p := range tx.Postings {
		sum += p.Amount
	}
	if sum != 0 {
		return fmt.Errorf("ledger: postings must sum to zero, got %d", sum)
	}
	return nil
}

// Post validates and stores a transaction. On any error the ledger is
// left unchanged.
func (l *Ledger) Post(tx Transaction) error {
	if err := validate(tx); err != nil {
		return err
	}
	if idx, ok := l.byID[tx.ID]; ok {
		stored := l.txs[idx]
		if sameContent(stored, tx) {
			return nil // idempotent: equivalent content, do not duplicate
		}
		return ErrConflict
	}
	l.txs = append(l.txs, deepCopy(tx))
	l.byID[tx.ID] = len(l.txs) - 1
	return nil
}

// sameContent reports whether two transactions carry byte-for-byte
// equivalent content. ReversesID is intentionally excluded so that a
// reversal re-posted with its own content is still idempotent.
func sameContent(a, b Transaction) bool {
	if !a.Date.Equal(b.Date) {
		return false
	}
	if a.Memo != b.Memo {
		return false
	}
	if len(a.Postings) != len(b.Postings) {
		return false
	}
	for i := range a.Postings {
		if a.Postings[i].Account != b.Postings[i].Account ||
			a.Postings[i].Amount != b.Postings[i].Amount {
			return false
		}
	}
	return true
}

// deepCopy returns a copy of tx with an independent Postings slice.
func deepCopy(tx Transaction) Transaction {
	out := Transaction{
		ID:         tx.ID,
		Date:       tx.Date,
		Postings:   make([]Posting, len(tx.Postings)),
		Memo:       tx.Memo,
		ReversesID: tx.ReversesID,
	}
	copy(out.Postings, tx.Postings)
	return out
}

// Reverse creates a new transaction that negates every posting of the
// transaction with the given ID. The new transaction has ID "<id>-rev",
// the given date, memo "reversal of <id>", and ReversesID set to id.
// Calling Reverse again for the same ID returns the existing reversal
// and nil (idempotent). Unknown IDs return ErrNotFound.
func (l *Ledger) Reverse(id string, date time.Time) (Transaction, error) {
	idx, ok := l.byID[id]
	if !ok {
		return Transaction{}, ErrNotFound
	}
	revID := id + "-rev"
	if existing, ok := l.byID[revID]; ok {
		return deepCopy(l.txs[existing]), nil
	}
	orig := l.txs[idx]
	rev := Transaction{
		ID:         revID,
		Date:       date,
		Memo:       "reversal of " + id,
		ReversesID: id,
		Postings:   make([]Posting, len(orig.Postings)),
	}
	for i, p := range orig.Postings {
		rev.Postings[i] = Posting{Account: p.Account, Amount: -p.Amount}
	}
	if err := l.Post(rev); err != nil {
		return Transaction{}, err
	}
	return deepCopy(l.txs[l.byID[revID]]), nil
}

// Balance returns the signed sum of all postings for the account.
func (l *Ledger) Balance(account string) Amount {
	var sum Amount
	for _, tx := range l.txs {
		for _, p := range tx.Postings {
			if p.Account == account {
				sum += p.Amount
			}
		}
	}
	return sum
}

// Transactions returns a date-then-ID sorted snapshot of all stored
// transactions. Mutating the returned slice does not affect the ledger.
func (l *Ledger) Transactions() []Transaction {
	out := make([]Transaction, len(l.txs))
	for i, tx := range l.txs {
		out[i] = deepCopy(tx)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Date.Equal(out[j].Date) {
			return out[i].Date.Before(out[j].Date)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// StatementLine is one posting within a statement window.
type StatementLine struct {
	TransactionID string
	Date          time.Time
	Amount        Amount
	Memo          string
}

// Statement is a windowed view of one account's activity.
type Statement struct {
	Account string
	From    time.Time
	To      time.Time
	Opening Amount
	Closing Amount
	Lines   []StatementLine
}

// Statement returns the windowed activity for the given account.
// Opening is the balance strictly before from; Closing is the balance
// strictly before to. Lines contains one entry per posting in the
// window [from, to), sorted by date then transaction ID. An account
// that never appears in any transaction returns ErrNotFound.
func (l *Ledger) Statement(account string, from, to time.Time) (Statement, error) {
	type entry struct {
		txID  string
		date  time.Time
		net   Amount
		lines []StatementLine
	}
	var all []entry
	for _, tx := range l.txs {
		var net Amount
		var lines []StatementLine
		for _, p := range tx.Postings {
			if p.Account == account {
				net += p.Amount
				lines = append(lines, StatementLine{
					TransactionID: tx.ID,
					Date:          tx.Date,
					Amount:        p.Amount,
					Memo:          tx.Memo,
				})
			}
		}
		if len(lines) > 0 {
			all = append(all, entry{tx.ID, tx.Date, net, lines})
		}
	}
	if len(all) == 0 {
		return Statement{}, ErrNotFound
	}

	var opening, closing Amount
	var out []StatementLine
	for _, e := range all {
		if e.date.Before(from) {
			opening += e.net
		}
		if e.date.Before(to) {
			closing += e.net
		}
		if !e.date.Before(from) && e.date.Before(to) {
			out = append(out, e.lines...)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Date.Equal(out[j].Date) {
			return out[i].Date.Before(out[j].Date)
		}
		return out[i].TransactionID < out[j].TransactionID
	})

	return Statement{
		Account: account,
		From:    from,
		To:      to,
		Opening: opening,
		Closing: closing,
		Lines:   out,
	}, nil
}
