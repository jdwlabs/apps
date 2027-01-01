package ingest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"apps/backend/finance-service/connector"
	"apps/backend/finance-service/ledger"
)

func record(row int, id string, status ledger.Status, micros int64) connector.Record {
	r := connector.Record{
		SourceAccountRef: "ref",
		ExternalID:       id,
		Status:           status,
		Amount:           ledger.Money{Microunits: micros, Currency: "USD"},
		RowNumber:        row,
		Description:      "made up",
	}
	if status == ledger.StatusPending {
		r.AuthorizedDate = "2000-01-01"
	} else {
		r.PostedDate = "2000-01-01"
	}
	return r
}

var testAccounts = map[string]ledger.Account{
	"ref":   {ID: "a-1", Currency: "USD"},
	"other": {ID: "a-2", Currency: "USD"},
}

func commit(t *testing.T, store ledger.Store, digest string, records ...connector.Record) Report {
	t.Helper()
	report, err := Commit(context.Background(), store, Request{
		Connector: connector.Description{Name: "test", Version: "1"},
		Accounts:  testAccounts,
		Source:    "made-up-bank",
		Parts:     []Part{{Digest: digest, Result: connector.ParseResult{Records: records}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func view(t *testing.T, store ledger.Store) ledger.State {
	t.Helper()
	state, err := store.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestAReusedIDWithNewContentIsHeldOnceAndNeverOverwrites(t *testing.T) {
	store := ledger.NewMemoryStore()
	commit(t, store, "one", record(1, "x", ledger.StatusPosted, -5))
	if got := commit(t, store, "two", record(1, "x", ledger.StatusPosted, -6)); got.Held != 1 {
		t.Errorf("%+v", got)
	}
	if got := commit(t, store, "three", record(1, "x", ledger.StatusPosted, -6)); got.Skipped != 1 {
		t.Errorf("%+v", got)
	}
	state := view(t, store)
	if len(state.Transactions) != 1 || state.Transactions[0].Amount.Microunits != -5 ||
		state.Review[0].Reason != ledger.ReviewConflict {
		t.Errorf("%+v", state)
	}
}

func TestAHeldRowInAnotherStateIsNotARepeat(t *testing.T) {
	store := ledger.NewMemoryStore()
	commit(t, store, "one", record(1, "x", ledger.StatusPosted, -5))
	commit(t, store, "two", record(1, "x", ledger.StatusPosted, -6))
	if got := commit(t, store, "three", record(1, "x", ledger.StatusVoid, -6)); got.Held != 1 || got.Skipped != 0 {
		t.Errorf("void: %+v", got)
	}

	store = ledger.NewMemoryStore()
	correction := record(1, "y", ledger.StatusPosted, -4)
	correction.CorrectionAction, correction.CorrectsExternalID = connector.ActionReplace, "x"
	commit(t, store, "one", correction)
	// Dated alike, so that only the state tells the two rows apart.
	pending := record(1, "y", ledger.StatusPending, -4)
	commit(t, store, "two", pending)
	if got := commit(t, store, "three", record(1, "y", ledger.StatusPosted, -4)); got.Held != 1 || got.Skipped != 0 {
		t.Errorf("posted: %+v", got)
	}
}

func TestAFileReadAgainCanSettleItsPendingRow(t *testing.T) {
	store := ledger.NewMemoryStore()
	commit(t, store, "one", record(1, "x", ledger.StatusPending, -5))
	got := commit(t, store, "one", record(1, "x", ledger.StatusPosted, -5))
	state := view(t, store)
	if got.Accepted != 1 || got.Held != 0 || len(state.Transactions) != 1 ||
		state.Transactions[0].Status != ledger.StatusPosted {
		t.Errorf("%+v %+v", got, state.Transactions)
	}
}

func TestAnExternalIDIsScopedToItsAccount(t *testing.T) {
	store := ledger.NewMemoryStore()
	other := record(2, "x", ledger.StatusPosted, -5)
	other.SourceAccountRef = "other"
	if got := commit(t, store, "one", record(1, "x", ledger.StatusPosted, -5), other); got.Accepted != 2 {
		t.Errorf("%+v", got)
	}
}

func TestRowsWithoutIDs(t *testing.T) {
	store := ledger.NewMemoryStore()
	first := commit(t, store, "one", record(1, "", ledger.StatusPosted, -5), record(2, "", ledger.StatusPosted, -5))
	overlap := commit(t, store, "two", record(1, "", ledger.StatusPosted, -5))
	if first.Accepted != 2 || overlap.Held != 1 || len(view(t, store).Transactions) != 2 {
		t.Errorf("first %+v, overlap %+v", first, overlap)
	}
}

func TestALatePendingCopyDoesNotUndoASettledRow(t *testing.T) {
	store := ledger.NewMemoryStore()
	commit(t, store, "one", record(1, "x", ledger.StatusPosted, -5))
	got := commit(t, store, "two", record(1, "x", ledger.StatusPending, -4))
	if got.Skipped != 1 || view(t, store).Transactions[0].Status != ledger.StatusPosted {
		t.Errorf("%+v", got)
	}
}

func TestARejectedRowImportsOnceFixed(t *testing.T) {
	store := ledger.NewMemoryStore()
	bad := record(1, "x", ledger.StatusPosted, -5)
	for name, breakIt := range map[string]func(*connector.Record){
		"currency":   func(r *connector.Record) { r.Amount.Currency = "usd" },
		"date":       func(r *connector.Record) { r.PostedDate = "2000-02-30" },
		"no date":    func(r *connector.Record) { r.PostedDate = "" },
		"status":     func(r *connector.Record) { r.Status = "other" },
		"account":    func(r *connector.Record) { r.SourceAccountRef = "unmapped" },
		"correction": func(r *connector.Record) { r.CorrectionAction = connector.ActionDelete },
		"action":     func(r *connector.Record) { r.CorrectionAction = "other" },
	} {
		broken := bad
		breakIt(&broken)
		if got := commit(t, store, "one", broken); len(got.RowErrors) != 1 || got.Accepted != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := commit(t, store, "one", bad); got.Accepted != 1 {
		t.Errorf("%+v", got)
	}
}

type endless struct{}

func (endless) Fetch(context.Context, string) (connector.Page, error) {
	return connector.Page{Next: "again"}, nil
}

func (endless) Describe() connector.Description { return connector.Description{} }

func (endless) Parse(context.Context, []byte, connector.Profile) (connector.ParseResult, error) {
	return connector.ParseResult{}, nil
}

func TestNothingIsStoredWhenTheWholeImportFails(t *testing.T) {
	ctx := context.Background()
	store := ledger.NewMemoryStore()
	good := record(1, "x", ledger.StatusPosted, -5)
	for want, result := range map[error]connector.ParseResult{
		ErrRowNumbers:     {Records: []connector.Record{good, good}},
		ErrCostsNotStored: {Records: []connector.Record{good}, CostObservations: []connector.CostObservation{{}}},
	} {
		_, err := Commit(ctx, store, Request{Source: "made-up-bank", Parts: []Part{{Digest: "d", Result: result}}})
		if !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	if _, err := Pull(ctx, store, endless{}, endless{}, Request{Source: "made-up-bank"}); !errors.Is(err, ErrEndlessSource) {
		t.Errorf("got %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Commit(cancelled, store, Request{Source: "made-up-bank"}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if state := view(t, store); len(state.Batches)+len(state.Transactions) != 0 {
		t.Errorf("%+v", state)
	}
}

func TestAHeldCorrectionReservesItsOwnID(t *testing.T) {
	store := ledger.NewMemoryStore()
	commit(t, store, "one", record(1, "x", ledger.StatusPosted, -5))
	correction := record(1, "y", ledger.StatusPosted, -4)
	correction.CorrectionAction, correction.CorrectsExternalID = connector.ActionReplace, "x"
	commit(t, store, "two", correction)
	got := commit(t, store, "three", record(1, "y", ledger.StatusPosted, -4))
	if got.Accepted != 0 || got.Held != 1 || len(view(t, store).Transactions) != 1 {
		t.Errorf("%+v", got)
	}
}

func TestOverlappingPagesOfOnePullCountASharedRowOnce(t *testing.T) {
	store := ledger.NewMemoryStore()
	shared := record(1, "", ledger.StatusPosted, -5)
	report, err := Commit(context.Background(), store, Request{
		Connector: connector.Description{Name: "test", Version: "1"},
		Accounts:  testAccounts,
		Source:    "made-up-bank",
		Parts: []Part{
			{Digest: "page one", Result: connector.ParseResult{Records: []connector.Record{shared}}},
			{Digest: "page two", Result: connector.ParseResult{Records: []connector.Record{shared}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Accepted != 1 || report.Held != 1 {
		t.Errorf("%+v", report)
	}
}

func TestARowThatGainsAnIDIsHeld(t *testing.T) {
	for name, second := range map[string]ledger.Status{"new": ledger.StatusPosted, "settling": ledger.StatusPosted} {
		store := ledger.NewMemoryStore()
		if name == "settling" {
			commit(t, store, "pending", record(1, "x", ledger.StatusPending, -4))
		}
		commit(t, store, "one", record(1, "", ledger.StatusPosted, -5))
		got := commit(t, store, "two", record(1, "x", second, -5))
		if got.Accepted != 0 || got.Held != 1 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestTheSourceIsTheInstitutionNotTheConnector(t *testing.T) {
	store := ledger.NewMemoryStore()
	commit(t, store, "one", record(1, "x", ledger.StatusPosted, -5))
	state := view(t, store)
	if state.Transactions[0].Source != "made-up-bank" || state.Batches[0].Source != "made-up-bank" {
		t.Errorf("%+v", state)
	}
}

func TestTheSameFileCanGoToAnotherAccount(t *testing.T) {
	store := ledger.NewMemoryStore()
	row := record(1, "", ledger.StatusPosted, -5)
	commit(t, store, "one", row)
	row.SourceAccountRef = "other"
	if got := commit(t, store, "one", row); got.Accepted != 1 {
		t.Errorf("%+v", got)
	}
}

func TestAnImportThatCannotBeIdentifiedIsRefused(t *testing.T) {
	for want, request := range map[error]Request{
		ErrNoSource: {Parts: []Part{{Digest: "d"}}},
		ErrNoDigest: {Source: "made-up-bank", Parts: []Part{{}}},
	} {
		if _, err := Commit(context.Background(), ledger.NewMemoryStore(), request); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
}

func TestTheResultNamesThePartOfARowErrorAndKeepsWarnings(t *testing.T) {
	report, err := Commit(context.Background(), ledger.NewMemoryStore(), Request{
		Source:   "made-up-bank",
		Accounts: testAccounts,
		Parts: []Part{
			{Digest: "one", Result: connector.ParseResult{}},
			{Digest: "two", Result: connector.ParseResult{
				Warnings:  []string{"a warning"},
				RowErrors: []connector.RowError{{RowNumber: 3, Reason: "unreadable"}},
				Records:   []connector.Record{record(4, "x", "other", -5)},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(report.Warnings, []string{"a warning"}) || len(report.RowErrors) != 2 ||
		report.RowErrors[0].Part != 2 || report.RowErrors[1].Part != 2 || report.RowErrors[1].RowNumber != 4 {
		t.Errorf("%+v", report)
	}
}

func TestARowInAnotherCurrencyThanItsAccountIsRefused(t *testing.T) {
	store := ledger.NewMemoryStore()
	row := record(1, "x", ledger.StatusPosted, -5)
	row.Amount.Currency = "EUR"
	if got := commit(t, store, "one", row); len(got.RowErrors) != 1 || got.Accepted+got.Held != 0 {
		t.Errorf("%+v", got)
	}
}

func TestARowWithoutAnIDIsComparedWithHeldRows(t *testing.T) {
	store := ledger.NewMemoryStore()
	correction := record(1, "y", ledger.StatusPosted, -4)
	correction.CorrectionAction, correction.CorrectsExternalID = connector.ActionReplace, "x"
	commit(t, store, "one", correction)
	if got := commit(t, store, "two", record(1, "", ledger.StatusPosted, -4)); got.Held != 1 || got.Accepted != 0 {
		t.Errorf("%+v", got)
	}
}

func TestARepeatOfAHeldRowIsNotHeldAgain(t *testing.T) {
	store := ledger.NewMemoryStore()
	commit(t, store, "one", record(1, "", ledger.StatusPosted, -5))
	commit(t, store, "two", record(1, "x", ledger.StatusPosted, -5))
	if got := commit(t, store, "three", record(1, "x", ledger.StatusPosted, -5)); got.Skipped != 1 || got.Held != 0 {
		t.Errorf("%+v", got)
	}
}

func TestAFileReadAgainUnderOtherRowNumbersAddsNothing(t *testing.T) {
	for name, second := range map[string][]connector.Record{
		"renumbered":  {record(2, "", ledger.StatusPosted, -5), record(3, "", ledger.StatusPosted, -5)},
		"gains ids":   {record(3, "x", ledger.StatusPosted, -5), record(4, "y", ledger.StatusPosted, -5)},
		"new reading": {record(3, "", ledger.StatusPosted, -6)},
		"same rows":   {record(1, "", ledger.StatusPosted, -6)},
	} {
		store := ledger.NewMemoryStore()
		commit(t, store, "one", record(1, "", ledger.StatusPosted, -5), record(2, "", ledger.StatusPosted, -5))
		got := commit(t, store, "one", second...)
		if got.Accepted != 0 || got.Held == 0 || len(view(t, store).Transactions) != 2 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestAnIDThatChangesBetweenReadingsOfAFileIsHeld(t *testing.T) {
	store := ledger.NewMemoryStore()
	commit(t, store, "one", record(1, "x", ledger.StatusPosted, -5))
	if got := commit(t, store, "one", record(1, "y", ledger.StatusPosted, -5)); got.Accepted != 0 || got.Held != 1 {
		t.Errorf("%+v", got)
	}
}

func TestIdenticalPagesOfOnePullAreHeldNotDropped(t *testing.T) {
	part := Part{Digest: "page", Result: connector.ParseResult{
		Records: []connector.Record{record(1, "", ledger.StatusPosted, -5)},
	}}
	report, err := Commit(context.Background(), ledger.NewMemoryStore(), Request{
		Source:   "made-up-bank",
		Accounts: testAccounts,
		Parts:    []Part{part, part},
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Accepted != 1 || report.Held != 1 || report.Skipped != 0 {
		t.Errorf("%+v", report)
	}
}

func TestARowWithAnIDIsComparedWithAHeldCorrectionWithoutOne(t *testing.T) {
	store := ledger.NewMemoryStore()
	correction := record(1, "", ledger.StatusPosted, -4)
	correction.CorrectionAction, correction.CorrectsExternalID = connector.ActionReplace, "x"
	commit(t, store, "one", correction)
	if got := commit(t, store, "two", record(1, "z", ledger.StatusPosted, -4)); got.Held != 1 || got.Accepted != 0 {
		t.Errorf("%+v", got)
	}
}

func TestTheSourceNameIsComparedWithoutCaseOrSpacing(t *testing.T) {
	store := ledger.NewMemoryStore()
	for i, source := range []string{"made up bank", " Made  Up Bank "} {
		_, err := Commit(context.Background(), store, Request{
			Source:   source,
			Accounts: testAccounts,
			Parts: []Part{{Digest: source, Result: connector.ParseResult{
				Records: []connector.Record{record(1, "x", ledger.StatusPosted, -5)},
			}}},
		})
		if err != nil {
			t.Fatal(i, err)
		}
	}
	if state := view(t, store); len(state.Transactions) != 1 || len(state.Review) != 0 {
		t.Errorf("%+v", state)
	}
	_, err := Commit(context.Background(), store, Request{Source: "  "})
	if !errors.Is(err, ErrNoSource) {
		t.Errorf("got %v", err)
	}
}
