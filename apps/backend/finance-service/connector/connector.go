// Package connector is the contract between a source of financial records and
// the ledger. Every implementation must pass connectortest.
package connector

import (
	"context"

	"apps/backend/finance-service/ledger"
)

// Description names a connector. A change in behaviour needs a new Version,
// because old batches record the one that produced them.
type Description struct {
	Name         string
	Version      string
	Formats      []string
	Capabilities []Capability
}

type Capability string

const (
	Replacements Capability = "replacements"
	Deletions    Capability = "deletions"
)

// Profile says how to read one kind of input. It is versioned separately from
// the connector and retains no sample rows.
type Profile struct {
	Name    string
	Version string
}

type CorrectionAction string

const (
	ActionReplace CorrectionAction = "replace"
	ActionDelete  CorrectionAction = "delete"
)

// Record is one normalised row of an input.
type Record struct {
	// SourceAccountRef is the input's own label for an account, which the
	// caller maps to a ledger account. It is never used to infer one.
	SourceAccountRef string
	ExternalID       string
	Status           ledger.Status
	PostedDate       ledger.Date
	AuthorizedDate   ledger.Date
	Amount           ledger.Money
	Description      string
	Merchant         string
	SourceType       string
	// RowNumber is 1-based and unique within one input.
	RowNumber          int
	CorrectsExternalID string
	CorrectionAction   CorrectionAction
}

// CostObservation is a non-cash cost. It never enters cash totals.
type CostObservation struct {
	Service     string
	PeriodStart ledger.Date
	PeriodEnd   ledger.Date
	Quantity    string
	Unit        string
	Rate        string
	Amount      ledger.Money
	Method      string
	Confidence  string
	ExternalID  string
	RowNumber   int
}

type StatementMetadata struct {
	PeriodStart    ledger.Date
	PeriodEnd      ledger.Date
	OpeningBalance *ledger.Money
	ClosingBalance *ledger.Money
	Currency       string
}

// RowError rejects one row. Reason must not repeat anything from the row,
// because it is shown and may be logged.
type RowError struct {
	RowNumber int
	Reason    string
}

type ParseResult struct {
	Records          []Record
	CostObservations []CostObservation
	Statement        *StatementMetadata
	RowErrors        []RowError
	Warnings         []string
}

// Connector turns input bytes into records. Parse is deterministic and free of
// side effects; storing is the caller's job. A returned error is fatal, so
// nothing from that input is kept; a single bad row is a RowError instead.
type Connector interface {
	Describe() Description
	Parse(ctx context.Context, input []byte, profile Profile) (ParseResult, error)
}

// Page is one piece of a pulled input. An empty Next ends the walk.
type Page struct {
	Data []byte
	Next string
}

// Source is a connector's optional pull side. Fetched pages go through Parse
// and the same import path as a file. Fetch must return when ctx is done.
type Source interface {
	Fetch(ctx context.Context, cursor string) (Page, error)
}
