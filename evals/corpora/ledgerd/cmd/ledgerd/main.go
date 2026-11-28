// Command ledgerd is a small CLI over the ledger package.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"example.com/ledgerd/ledger"
)

// wireTx is the JSON shape of a single transaction file for `post`.
type wireTx struct {
	ID         string     `json:"id"`
	Date       time.Time  `json:"date"`
	Memo       string     `json:"memo,omitempty"`
	ReversesID string     `json:"reverses_id,omitempty"`
	Postings   []wirePost `json:"postings"`
}

type wirePost struct {
	Account string        `json:"account"`
	Amount  ledger.Amount `json:"amount"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: ledgerd <post|balance|statement> ...")
		return 1
	}
	switch args[0] {
	case "post":
		return runPost(args[1:], stdout, stderr)
	case "balance":
		return runBalance(args[1:], stdout, stderr)
	case "statement":
		return runStatement(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\nusage: ledgerd <post|balance|statement> ...\n", args[0])
		return 1
	}
}

func runPost(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 && len(args) != 2 {
		fmt.Fprintln(stderr, "usage: ledgerd post <file.json> [ledger.json]")
		return 1
	}
	info, err := os.Stat(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "post: %v\n", err)
		return 1
	}
	if !info.Mode().IsRegular() {
		fmt.Fprintf(stderr, "post: %s is not a regular file\n", args[0])
		return 1
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "post: %v\n", err)
		return 1
	}
	var wt wireTx
	if err := json.Unmarshal(data, &wt); err != nil {
		fmt.Fprintf(stderr, "post: invalid transaction file: %v\n", err)
		return 1
	}
	tx := ledger.Transaction{
		ID:         wt.ID,
		Date:       wt.Date,
		Memo:       wt.Memo,
		ReversesID: wt.ReversesID,
		Postings:   make([]ledger.Posting, 0, len(wt.Postings)),
	}
	for _, p := range wt.Postings {
		tx.Postings = append(tx.Postings, ledger.Posting{Account: p.Account, Amount: p.Amount})
	}
	l, err := loadLedger(args, 1)
	if err != nil {
		fmt.Fprintf(stderr, "post: %v\n", err)
		return 1
	}
	if err := l.Post(tx); err != nil {
		fmt.Fprintf(stderr, "post: %v\n", err)
		return 1
	}
	if len(args) == 2 {
		if err := saveLedger(args[1], l); err != nil {
			fmt.Fprintf(stderr, "post: %v\n", err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "posted %s\n", tx.ID)
	return 0
}

func runBalance(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 && len(args) != 2 {
		fmt.Fprintln(stderr, "usage: ledgerd balance <account> [ledger.json]")
		return 1
	}
	l, err := loadLedger(args, 1)
	if err != nil {
		fmt.Fprintf(stderr, "balance: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "balance %s %d\n", args[0], int64(l.Balance(args[0])))
	return 0
}

func runStatement(args []string, stdout, stderr io.Writer) int {
	if len(args) != 3 && len(args) != 4 {
		fmt.Fprintln(stderr, "usage: ledgerd statement <account> <from> <to> [ledger.json]")
		return 1
	}
	account, fromS, toS := args[0], args[1], args[2]
	from, err := time.Parse(time.RFC3339, fromS)
	if err != nil {
		fmt.Fprintf(stderr, "statement: invalid from date %q: %v\n", fromS, err)
		return 1
	}
	to, err := time.Parse(time.RFC3339, toS)
	if err != nil {
		fmt.Fprintf(stderr, "statement: invalid to date %q: %v\n", toS, err)
		return 1
	}
	l, err := loadLedger(args, 3)
	if err != nil {
		fmt.Fprintf(stderr, "statement: %v\n", err)
		return 1
	}
	return statement(l, account, from, to, stdout, stderr)
}

func loadLedger(args []string, stateArg int) (*ledger.Ledger, error) {
	l := ledger.New()
	if len(args) <= stateArg {
		return l, nil
	}
	f, err := os.Open(args[stateArg])
	if err != nil {
		if os.IsNotExist(err) {
			return l, nil
		}
		return nil, err
	}
	defer f.Close()
	if err := l.ReadJSON(f); err != nil {
		return nil, err
	}
	return l, nil
}

func saveLedger(path string, l *ledger.Ledger) error {
	var buf bytes.Buffer
	if err := l.WriteJSON(&buf); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

// statement renders the windowed activity for account on l. It is
// separate from runStatement so tests can exercise the happy path with
// a populated ledger.
func statement(l *ledger.Ledger, account string, from, to time.Time, stdout, stderr io.Writer) int {
	st, err := l.Statement(account, from, to)
	if err != nil {
		if errors.Is(err, ledger.ErrNotFound) {
			fmt.Fprintf(stderr, "statement: account %q not found\n", account)
			return 1
		}
		fmt.Fprintf(stderr, "statement: %v\n", err)
		return 1
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "statement %s\n", st.Account)
	fmt.Fprintf(&buf, "opening %d\n", int64(st.Opening))
	fmt.Fprintf(&buf, "closing %d\n", int64(st.Closing))
	for _, line := range st.Lines {
		fmt.Fprintf(&buf, "%s %s %d %s\n",
			line.Date.Format(time.RFC3339), line.TransactionID, int64(line.Amount), line.Memo)
	}
	_, err = stdout.Write(buf.Bytes())
	return 0
}
