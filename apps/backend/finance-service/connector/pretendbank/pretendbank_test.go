package pretendbank_test

import (
	"context"
	"testing"
	"time"

	"apps/backend/finance-service/connector"
	"apps/backend/finance-service/connector/connectortest"
	"apps/backend/finance-service/connector/pretendbank"
	"apps/backend/finance-service/ingest"
	"apps/backend/finance-service/ledger"
)

func TestContract(t *testing.T) {
	good := `{"id":"t-1","status":"posted","date":"2000-02-01","micros":-1,"currency":"USD"}`
	usd := func(micros int64) ledger.Money { return ledger.Money{Microunits: micros, Currency: "USD"} }
	connectortest.Run(t, connectortest.Suite{
		Connector: pretendbank.Bank{},
		Valid: []byte(`[
			{"id":"t-1","status":"posted","date":"2000-02-01","micros":-1250000,"currency":"USD","description":"Made Up Shop"},
			{"id":"t-2","status":"pending","date":"2000-02-02","micros":-40000,"currency":"USD","description":"Made Up Garage"},
			{"status":"posted","date":"2000-02-03","micros":7000000,"currency":"USD","description":"Made Up Payer"}
		]`),
		Expected: []connector.Record{
			{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-1", Status: ledger.StatusPosted,
				PostedDate: "2000-02-01", Amount: usd(-1250000), Description: "Made Up Shop", RowNumber: 1},
			{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-2", Status: ledger.StatusPending,
				AuthorizedDate: "2000-02-02", Amount: usd(-40000), Description: "Made Up Garage", RowNumber: 2},
			{SourceAccountRef: pretendbank.AccountRef, Status: ledger.StatusPosted,
				PostedDate: "2000-02-03", Amount: usd(7000000), Description: "Made Up Payer", RowNumber: 3},
		},
		BadRow: []byte(`[` + good + `,{"status":"posted","date":"MARKER"}]`),
		BadRowExpected: connector.Record{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-1",
			Status: ledger.StatusPosted, PostedDate: "2000-02-01", Amount: usd(-1), RowNumber: 1},
		BadRowNumber: 2,
		BadValue:     "MARKER",
		Fatal:        []byte(`MARKER`),
		Replacement: []byte(`[{"id":"t-2","status":"posted","date":"2000-02-01","micros":-2,` +
			`"currency":"USD","corrects":"t-1","action":"replace"}]`),
		Deletion: []byte(`[{"id":"t-3","status":"void","date":"2000-02-01","micros":0,` +
			`"currency":"USD","corrects":"t-1","action":"delete"}]`),
		ExpectedReplacement: []connector.Record{{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-2",
			Status: ledger.StatusPosted, PostedDate: "2000-02-01", Amount: usd(-2), RowNumber: 1,
			CorrectsExternalID: "t-1", CorrectionAction: connector.ActionReplace}},
		ExpectedDeletion: []connector.Record{{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-3",
			Status: ledger.StatusVoid, PostedDate: "2000-02-01", Amount: usd(0), RowNumber: 1,
			CorrectsExternalID: "t-1", CorrectionAction: connector.ActionDelete}},
		PulledRows: 9,
		Source:     pretendbank.Bank{},
		Slow:       pretendbank.Bank{Delay: time.Second},
	})
}

func TestPullingTwiceCountsEverythingOnce(t *testing.T) {
	ctx := context.Background()
	store := ledger.NewMemoryStore()
	request := ingest.Request{
		Profile:  connector.Profile{Name: "default", Version: "1"},
		Source:   "pretend-institution",
		Accounts: map[string]ledger.Account{pretendbank.AccountRef: {ID: "a-1", Currency: "USD"}},
	}
	for run, want := range []ingest.Report{
		// pb-1 seen again on page 2 is skipped; the pending pb-3 settles.
		{Accepted: 6, Skipped: 1, Held: 2},
		{Skipped: 9},
	} {
		got, err := ingest.Pull(ctx, store, pretendbank.Bank{}, pretendbank.Bank{}, request)
		if err != nil {
			t.Fatal(err)
		}
		if got.Accepted != want.Accepted || got.Skipped != want.Skipped || got.Held != want.Held || len(got.RowErrors) != 0 {
			t.Errorf("run %d: %+v", run, got)
		}
		state, err := store.View(ctx)
		if err != nil {
			t.Fatal(err)
		}
		totals, err := ledger.PostedTotals(state.Transactions)
		if err != nil {
			t.Fatal(err)
		}
		// The replacement and the deletion wait for review, so the originals
		// are what count.
		if len(state.Transactions) != 5 || len(state.Review) != 2 || totals["USD"].Microunits != 60_500_000 {
			t.Errorf("run %d: %d transactions, %d held, total %d",
				run, len(state.Transactions), len(state.Review), totals["USD"].Microunits)
		}
	}
}
