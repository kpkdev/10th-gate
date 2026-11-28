# ledgerd — double-entry ledger

`ledgerd` is a deterministic in-memory double-entry ledger library in Go.
Money is integer minor units (`Amount int64`); there are no floats, no
external dependencies, and no wall-clock dependency in the core.

## Package

Module path: `example.com/ledgerd`. Public package: `ledger` under
`ledger/`.

## Core model

```go
type Amount int64

// A posting is signed: positive = debit, negative = credit.
type Posting struct {
    Account string
    Amount  Amount
}

type Transaction struct {
    ID       string
    Date     time.Time
    Postings []Posting
    Memo     string
}
```

## Core rules

- A transaction ID is required and unique.
- At least two postings are required.
- Account names are required and trimmed.
- Each posting amount must be non-zero.
- The postings must sum to exactly zero.
- `Post` must reject an invalid transaction and leave the ledger unchanged.
- `Balance(account)` returns the signed sum of postings for that account.
- `Transactions()` returns a stable, date-then-ID ordered snapshot.
- Stored transactions and their postings must be immutable: mutating the
  caller's slices after `Post` must not change the ledger.

## Idempotency

Posting the same transaction ID twice:

- if the second transaction is byte-for-byte equivalent in content
  (date, memo, ordered postings), `Post` returns `nil` and does not duplicate;
- if the content differs, `Post` returns a sentinel `ErrConflict`.

## Reversal

`Reverse(id string, date time.Time) (Transaction, error)` creates a new
transaction with fresh ID `<id>-rev`, negated postings, the same memo prefix
`reversal of <id>`, and a `ReversesID` link. It must be idempotent: reversing
the same transaction twice returns the existing reversal and `nil`.
An unknown ID returns `ErrNotFound`.

## Statements

`Statement(account string, from, to time.Time) (Statement, error)` returns:

```go
type Statement struct {
    Account  string
    Opening  Amount
    Closing  Amount
    Lines    []StatementLine
}
type StatementLine struct {
    TransactionID string
    Date          time.Time
    Amount        Amount
    Memo          string
}
```

`from` is inclusive, `to` is exclusive. Lines are date-then-ID ordered.
`Opening` is the account balance before `from`; `Closing` is the balance
before `to`. Unknown accounts return `ErrNotFound`.

## Persistence

`WriteJSON(io.Writer) error` writes a deterministic JSON representation; `ReadJSON(io.Reader) error` restores it and rejects malformed or unbalanced input. Round-trip must preserve transactions, balances, reversals and idempotency behaviour.

## CLI

`cmd/ledgerd/main.go` supports:

- `ledgerd post <file.json> [ledger.json]` — post one transaction from a JSON file
- `ledgerd balance <account> [ledger.json]`
- `ledgerd statement <account> <from> <to> [ledger.json]`

When the optional ledger file is supplied, it is loaded before the command and
written back after `post`, so `post` then `balance` works across invocations.

Errors go to stderr and exit non-zero. Successful output is deterministic.

## Quality bar

- `go test ./...` passes.
- Table-driven tests for validation, idempotency, reversal, statements,
  persistence and ordering.
- No external modules.
