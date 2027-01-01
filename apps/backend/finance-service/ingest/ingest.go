// Package ingest is the one path by which parsed records reach the ledger.
package ingest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"apps/backend/finance-service/connector"
	"apps/backend/finance-service/ledger"
)

// maxPages stops a source that never ends.
const maxPages = 1000

var (
	ErrCostsNotStored = errors.New("cost observations are not stored yet")
	ErrRowNumbers     = errors.New("row numbers must be positive and unique within an input")
	ErrEndlessSource  = errors.New("the source did not reach a last page")
	ErrNoSource       = errors.New("the import names no source")
	ErrNoDigest       = errors.New("an input has no digest")
)

// Part is the parse of one input.
type Part struct {
	Digest string
	Result connector.ParseResult
}

func Digest(input []byte) string {
	sum := sha256.Sum256(input)
	return hex.EncodeToString(sum[:])
}

type Request struct {
	Connector connector.Description
	Profile   connector.Profile
	// Source is the institution the data comes from. One connector can read
	// several, and their external ids must not collide. Case and spacing do not
	// tell two sources apart.
	Source string
	// Accounts maps each SourceAccountRef to a ledger account.
	Accounts map[string]ledger.Account
	Parts    []Part
}

type Report struct {
	BatchID string
	// Accepted rows are new transactions or settled pending ones.
	Accepted int
	// Skipped rows were already known.
	Skipped int
	// Held rows wait for review and count in no total.
	Held      int
	RowErrors []RowError
	Warnings  []string
}

// RowError is a rejected row and the input it was in.
type RowError struct {
	// Part counts inputs from 1; in a pull it is the page number.
	Part int
	connector.RowError
}

// Commit stores the parts as one batch, or nothing at all.
func Commit(ctx context.Context, store ledger.Store, request Request) (Report, error) {
	request.Source = strings.ToLower(strings.Join(strings.Fields(request.Source), " "))
	if err := check(request); err != nil {
		return Report{}, err
	}
	var report Report
	err := store.Update(ctx, func(state *ledger.State) error {
		report = Report{BatchID: rand.Text()}
		now := time.Now().UTC()
		run := newRun(state)
		for i, part := range request.Parts {
			run.part = map[string]bool{}
			report.Warnings = append(report.Warnings, part.Result.Warnings...)
			for _, rowError := range part.Result.RowErrors {
				report.RowErrors = append(report.RowErrors, RowError{Part: i + 1, RowError: rowError})
			}
			for _, record := range part.Result.Records {
				row := ledger.SourceRow{Digest: part.Digest, Row: record.RowNumber}
				if reason := run.apply(state, &report, request, row, record, now); reason != "" {
					report.RowErrors = append(report.RowErrors, RowError{
						Part:     i + 1,
						RowError: connector.RowError{RowNumber: record.RowNumber, Reason: reason},
					})
				}
			}
		}
		state.Batches = append(state.Batches, ledger.Batch{
			ID:               report.BatchID,
			Connector:        request.Connector.Name,
			ConnectorVersion: request.Connector.Version,
			ProfileVersion:   request.Profile.Version,
			Source:           request.Source,
			CompletedAt:      now,
			Accepted:         report.Accepted,
			Rejected:         len(report.RowErrors),
		})
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return report, nil
}

// Pull walks every page of a source and commits them as one batch, so a failure
// part-way leaves nothing behind.
func Pull(ctx context.Context, store ledger.Store, parser connector.Connector, source connector.Source, request Request) (Report, error) {
	request.Connector = parser.Describe()
	request.Parts = nil
	cursor := ""
	seen := map[string]bool{}
	for range maxPages {
		page, err := source.Fetch(ctx, cursor)
		if err != nil {
			return Report{}, fmt.Errorf("fetching a page: %w", err)
		}
		result, err := parser.Parse(ctx, page.Data, request.Profile)
		if err != nil {
			return Report{}, fmt.Errorf("parsing a page: %w", err)
		}
		request.Parts = append(request.Parts, Part{Digest: Digest(page.Data), Result: result})
		if page.Next == "" {
			return Commit(ctx, store, request)
		}
		if seen[page.Next] {
			break
		}
		seen[page.Next], cursor = true, page.Next
	}
	return Report{}, ErrEndlessSource
}

func check(request Request) error {
	if request.Source == "" {
		return ErrNoSource
	}
	for _, part := range request.Parts {
		if part.Digest == "" {
			return ErrNoDigest
		}
		if len(part.Result.CostObservations) > 0 {
			return ErrCostsNotStored
		}
		rows := map[int]bool{}
		for _, record := range part.Result.Records {
			if record.RowNumber <= 0 || rows[record.RowNumber] {
				return ErrRowNumbers
			}
			rows[record.RowNumber] = true
		}
	}
	return nil
}

// run is what one import needs to tell its own rows from earlier ones.
type run struct {
	// before is what earlier imports read, and files the inputs they read it
	// from, keyed with no row number.
	before map[ledger.SourceRow][]ledger.Reading
	files  map[ledger.SourceRow]bool
	// part holds the ids of what the current input has added. Only those may
	// look like one of its rows without being suspect.
	part map[string]bool
}

func newRun(state *ledger.State) *run {
	r := &run{before: maps.Clone(state.Rows), files: map[ledger.SourceRow]bool{}}
	for row := range r.before {
		row.Row = 0
		r.files[row] = true
	}
	return r
}

// sameReading ignores an id that only one of two readings of a row found.
func sameReading(a, b ledger.Reading) bool {
	if a.ExternalID == "" || b.ExternalID == "" {
		a.ExternalID, b.ExternalID = "", ""
	}
	return a == b
}

// apply stores or holds one record, or returns why it was refused.
func (r *run) apply(state *ledger.State, report *Report, request Request, row ledger.SourceRow, record connector.Record, now time.Time) string {
	if reason := Invalid(record); reason != "" {
		// Not marked as seen, so a fixed profile can import it later.
		return reason
	}
	account, mapped := request.Accounts[record.SourceAccountRef]
	if !mapped {
		return "no account is mapped for this row"
	}
	// Converting needs a dated rate, which nothing supplies.
	if record.Amount.Currency != account.Currency {
		return "the currency differs from the account's"
	}
	row.AccountID = account.ID
	reading := ledger.Reading{
		Status:             record.Status,
		Date:               ledger.Transaction{PostedDate: record.PostedDate, AuthorizedDate: record.AuthorizedDate}.EffectiveDate(),
		Amount:             record.Amount,
		Description:        record.Description,
		ExternalID:         record.ExternalID,
		CorrectsExternalID: record.CorrectsExternalID,
		Action:             string(record.CorrectionAction),
	}
	if slices.ContainsFunc(r.before[row], func(seen ledger.Reading) bool { return sameReading(seen, reading) }) {
		report.Skipped++
		return ""
	}
	// Clipped so that appending never writes into the stored slice.
	state.Rows[row] = append(slices.Clip(state.Rows[row]), reading)
	// A file read before should hold nothing new. A row that would add to it was
	// renumbered, reread differently or rejected then, which only a person can
	// tell apart.
	file := row
	file.Row = 0
	reread := r.files[file]

	proposed := ledger.Transaction{
		ID:             rand.Text(),
		AccountID:      account.ID,
		Status:         record.Status,
		AuthorizedDate: record.AuthorizedDate,
		PostedDate:     record.PostedDate,
		Amount:         record.Amount,
		Description:    record.Description,
		Merchant:       record.Merchant,
		Source:         request.Source,
		ExternalID:     record.ExternalID,
		Row:            row,
		BatchID:        report.BatchID,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	suspect := func(t ledger.Transaction) bool { return !r.part[t.ID] && looksLike(t, proposed) }
	defer func() { r.part[proposed.ID] = true }()

	if record.CorrectionAction != "" {
		hold(state, report, ledger.ReviewItem{
			Reason:             ledger.ReviewCorrection,
			Proposed:           proposed,
			CorrectsExternalID: record.CorrectsExternalID,
			Action:             string(record.CorrectionAction),
		})
		return ""
	}

	if record.ExternalID == "" {
		// Identical rows inside one input are real repeat purchases. A match
		// from anywhere else, even another page of one pull, is suspect.
		if reread || slices.ContainsFunc(state.Transactions, suspect) ||
			slices.ContainsFunc(state.Review, func(held ledger.ReviewItem) bool { return suspect(held.Proposed) }) {
			hold(state, report, ledger.ReviewItem{Reason: ledger.ReviewDuplicate, Proposed: proposed})
			return ""
		}
		state.Transactions = append(state.Transactions, proposed)
		report.Accepted++
		return ""
	}

	// A held row has claimed its id: accepting it now would count it beside
	// the transaction it was held against.
	if slices.ContainsFunc(state.Review, func(held ledger.ReviewItem) bool {
		return sameID(held.Proposed, proposed)
	}) && !slices.ContainsFunc(state.Transactions, func(t ledger.Transaction) bool {
		return sameID(t, proposed)
	}) {
		if slices.ContainsFunc(state.Review, func(held ledger.ReviewItem) bool {
			return held.Action == "" && held.Proposed.Status == proposed.Status &&
				sameID(held.Proposed, proposed) && looksLike(held.Proposed, proposed)
		}) {
			report.Skipped++
			return ""
		}
		hold(state, report, ledger.ReviewItem{Reason: ledger.ReviewConflict, Proposed: proposed})
		return ""
	}

	index := slices.IndexFunc(state.Transactions, func(t ledger.Transaction) bool {
		return sameID(t, proposed)
	})
	// The same row may have arrived before its source gave it an id.
	unnamed := slices.ContainsFunc(state.Transactions, func(t ledger.Transaction) bool {
		return t.ExternalID == "" && suspect(t)
	}) || slices.ContainsFunc(state.Review, func(held ledger.ReviewItem) bool {
		return held.Proposed.ExternalID == "" && suspect(held.Proposed)
	})
	settles := index >= 0 && state.Transactions[index].Status == ledger.StatusPending &&
		proposed.Status != ledger.StatusPending
	if (index < 0 && (reread || unnamed)) || (settles && unnamed) {
		hold(state, report, ledger.ReviewItem{Reason: ledger.ReviewDuplicate, Proposed: proposed})
		return ""
	}
	if index < 0 {
		state.Transactions = append(state.Transactions, proposed)
		report.Accepted++
		return ""
	}

	existing := state.Transactions[index]
	switch {
	case existing.Status == proposed.Status && looksLike(existing, proposed):
		report.Skipped++
	case existing.Status != ledger.StatusPending && proposed.Status == ledger.StatusPending &&
		existing.Amount.Currency == proposed.Amount.Currency:
		// A late pending copy of something that already settled.
		report.Skipped++
	case existing.Status == ledger.StatusPending && proposed.Status != ledger.StatusPending &&
		existing.Amount.Currency == proposed.Amount.Currency:
		proposed.ID, proposed.CreatedAt, proposed.BatchID = existing.ID, existing.CreatedAt, existing.BatchID
		state.Transactions[index] = proposed
		report.Accepted++
	default:
		hold(state, report, ledger.ReviewItem{Reason: ledger.ReviewConflict, Proposed: proposed})
	}
	return ""
}

// hold adds an item for review once, however many inputs repeat it.
func hold(state *ledger.State, report *Report, item ledger.ReviewItem) {
	if item.Proposed.ExternalID != "" && slices.ContainsFunc(state.Review, func(held ledger.ReviewItem) bool {
		return held.Reason == item.Reason && held.Action == item.Action &&
			held.CorrectsExternalID == item.CorrectsExternalID &&
			held.Proposed.Source == item.Proposed.Source &&
			held.Proposed.ExternalID == item.Proposed.ExternalID &&
			held.Proposed.Status == item.Proposed.Status &&
			looksLike(held.Proposed, item.Proposed)
	}) {
		report.Skipped++
		return
	}
	state.Review = append(state.Review, item)
	report.Held++
}

func sameID(a, b ledger.Transaction) bool {
	return a.AccountID == b.AccountID && a.Source == b.Source && a.ExternalID == b.ExternalID
}

func looksLike(a, b ledger.Transaction) bool {
	return a.AccountID == b.AccountID && a.EffectiveDate() == b.EffectiveDate() &&
		a.Amount == b.Amount && a.Description == b.Description
}

// Invalid says why a record can never be stored, quoting nothing from it, or
// returns "" for a well-formed one.
func Invalid(record connector.Record) string {
	switch {
	case record.SourceAccountRef == "":
		return "the row names no account"
	case !ledger.ValidCurrency(record.Amount.Currency):
		return "the currency is not a code"
	case record.PostedDate != "" && !record.PostedDate.Valid(),
		record.AuthorizedDate != "" && !record.AuthorizedDate.Valid():
		return "a date is not a calendar date"
	}
	switch record.CorrectionAction {
	case "":
	case connector.ActionReplace, connector.ActionDelete:
		if record.CorrectsExternalID == "" {
			return "a correction names no transaction"
		}
	default:
		return "the correction action is unknown"
	}
	switch record.Status {
	case ledger.StatusPosted:
		if record.PostedDate == "" {
			return "a posted row has no posted date"
		}
	case ledger.StatusPending, ledger.StatusVoid:
		if record.PostedDate == "" && record.AuthorizedDate == "" {
			return "the row has no date"
		}
	default:
		return "the status is unknown"
	}
	return ""
}
