package ledger

import (
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// wireLedger is the JSON document shape for a persisted ledger.
type wireLedger struct {
	Transactions []wireTx `json:"transactions"`
}

// wireTx is the JSON shape of one persisted transaction.
type wireTx struct {
	ID         string     `json:"id"`
	Date       time.Time  `json:"date"`
	Memo       string     `json:"memo,omitempty"`
	ReversesID string     `json:"reverses_id,omitempty"`
	Postings   []wirePost `json:"postings"`
}

// wirePost is the JSON shape of one persisted posting.
type wirePost struct {
	Account string `json:"account"`
	Amount  Amount `json:"amount"`
}

// WriteJSON serializes the ledger as deterministic, indented JSON with a
// trailing newline. Repeated writes of the same ledger state are
// byte-identical.
func (l *Ledger) WriteJSON(w io.Writer) error {
	txs := l.Transactions()
	wl := wireLedger{Transactions: make([]wireTx, 0, len(txs))}
	for _, tx := range txs {
		wt := wireTx{
			ID:         tx.ID,
			Date:       tx.Date,
			Memo:       tx.Memo,
			ReversesID: tx.ReversesID,
			Postings:   make([]wirePost, 0, len(tx.Postings)),
		}
		for _, p := range tx.Postings {
			wt.Postings = append(wt.Postings, wirePost{Account: p.Account, Amount: p.Amount})
		}
		wl.Transactions = append(wl.Transactions, wt)
	}
	data, err := json.MarshalIndent(wl, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

// ReadJSON loads a persisted ledger document into l. Every transaction
// is validated before any is stored; on any error the ledger is left
// unchanged.
func (l *Ledger) ReadJSON(r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	var wl wireLedger
	if err := json.Unmarshal(data, &wl); err != nil {
		return err
	}
	txs := make([]Transaction, 0, len(wl.Transactions))
	seen := make(map[string]bool, len(wl.Transactions))
	for _, wt := range wl.Transactions {
		if wt.ID != "" && seen[wt.ID] {
			return fmt.Errorf("ledger: duplicate transaction ID %q in document", wt.ID)
		}
		seen[wt.ID] = true
		tx := Transaction{
			ID:         wt.ID,
			Date:       wt.Date,
			Memo:       wt.Memo,
			ReversesID: wt.ReversesID,
			Postings:   make([]Posting, 0, len(wt.Postings)),
		}
		for _, wp := range wt.Postings {
			tx.Postings = append(tx.Postings, Posting{Account: wp.Account, Amount: wp.Amount})
		}
		if err := validate(tx); err != nil {
			return err
		}
		txs = append(txs, tx)
	}
	for _, tx := range txs {
		if err := l.Post(tx); err != nil {
			return err
		}
	}
	return nil
}
