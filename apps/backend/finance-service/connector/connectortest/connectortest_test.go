package connectortest_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"apps/backend/finance-service/connector"
	"apps/backend/finance-service/connector/connectortest"
	"apps/backend/finance-service/connector/pretendbank"
	"apps/backend/finance-service/ledger"
)

// broken is the pretend bank with its output damaged.
type broken struct {
	pretendbank.Bank
	undeclared bool
	damage     func(input []byte, result *connector.ParseResult)
}

func (b broken) Parse(ctx context.Context, input []byte, profile connector.Profile) (connector.ParseResult, error) {
	result, err := b.Bank.Parse(ctx, input, profile)
	if err == nil && b.damage != nil {
		b.damage(input, &result)
	}
	return result, err
}

func (b broken) Describe() connector.Description {
	d := b.Bank.Describe()
	if b.undeclared {
		d.Capabilities = nil
	}
	return d
}

// firstPageOnly is a source that loses everything after its first page.
type firstPageOnly struct{ pretendbank.Bank }

func (s firstPageOnly) Fetch(ctx context.Context, cursor string) (connector.Page, error) {
	if cursor != "" {
		return s.Bank.Fetch(ctx, cursor)
	}
	page, err := s.Bank.Fetch(ctx, cursor)
	page.Next = ""
	return page, err
}

func suite(damage func([]byte, *connector.ParseResult)) connectortest.Suite {
	good := `{"id":"t-1","status":"posted","date":"2000-02-01","micros":-1250000,"currency":"USD","description":"Made Up Shop"}`
	usd := func(micros int64) ledger.Money { return ledger.Money{Microunits: micros, Currency: "USD"} }
	return connectortest.Suite{
		Connector: broken{damage: damage},
		Valid: []byte(`[` + good + `,
			{"id":"t-2","status":"pending","date":"2000-02-02","micros":5000000,"currency":"USD","description":"Made Up Payer"}]`),
		Expected: []connector.Record{
			{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-1", Status: ledger.StatusPosted,
				PostedDate: "2000-02-01", Amount: usd(-1250000), Description: "Made Up Shop", RowNumber: 1},
			{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-2", Status: ledger.StatusPending,
				AuthorizedDate: "2000-02-02", Amount: usd(5000000), Description: "Made Up Payer", RowNumber: 2},
		},
		BadRow: []byte(`[` + good + `,{"status":"posted","date":"MARKER"}]`),
		BadRowExpected: connector.Record{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-1",
			Status: ledger.StatusPosted, PostedDate: "2000-02-01", Amount: usd(-1250000),
			Description: "Made Up Shop", RowNumber: 1},
		BadRowNumber: 2,
		BadValue:     "MARKER",
		Fatal:        []byte(`MARKER`),
		Replacement: []byte(`[{"id":"t-3","status":"posted","date":"2000-02-01","micros":-2,` +
			`"currency":"USD","corrects":"t-1","action":"replace"}]`),
		Deletion: []byte(`[{"id":"t-4","status":"void","date":"2000-02-01","micros":0,` +
			`"currency":"USD","corrects":"t-1","action":"delete"}]`),
		ExpectedReplacement: []connector.Record{{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-3",
			Status: ledger.StatusPosted, PostedDate: "2000-02-01", Amount: usd(-2), RowNumber: 1,
			CorrectsExternalID: "t-1", CorrectionAction: connector.ActionReplace}},
		ExpectedDeletion: []connector.Record{{SourceAccountRef: pretendbank.AccountRef, ExternalID: "t-4",
			Status: ledger.StatusVoid, PostedDate: "2000-02-01", Amount: usd(0), RowNumber: 1,
			CorrectsExternalID: "t-1", CorrectionAction: connector.ActionDelete}},
		Source:     pretendbank.Bank{},
		Slow:       pretendbank.Bank{Delay: time.Second},
		PulledRows: 9,
	}
}

func each(change func(*connector.Record)) func([]byte, *connector.ParseResult) {
	return func(_ []byte, result *connector.ParseResult) {
		for i := range result.Records {
			change(&result.Records[i])
		}
	}
}

func TestTheSuitePassesASoundConnector(t *testing.T) {
	if err := connectortest.Check(suite(nil)); err != nil {
		t.Fatal(err)
	}
}

func TestTheSuiteFailsABrokenConnector(t *testing.T) {
	for name, damage := range map[string]func([]byte, *connector.ParseResult){
		"flipped sign":   each(func(r *connector.Record) { r.Amount.Microunits = -r.Amount.Microunits }),
		"cents":          each(func(r *connector.Record) { r.Amount.Microunits /= 10_000 }),
		"wrong currency": each(func(r *connector.Record) { r.Amount.Currency = "EUR" }),
		"dropped row": func(_ []byte, result *connector.ParseResult) {
			if len(result.Records) > 1 {
				result.Records = result.Records[:len(result.Records)-1]
			}
		},
		"dropped ids":        each(func(r *connector.Record) { r.ExternalID = "" }),
		"one id for all":     each(func(r *connector.Record) { r.ExternalID = "same" }),
		"everything pending": each(func(r *connector.Record) { r.Status = ledger.StatusPending }),
		"junk posted date": each(func(r *connector.Record) {
			if r.Status == ledger.StatusPending {
				r.PostedDate = "junk"
			}
		}),
		"warning quoting the input": func(input []byte, result *connector.ParseResult) {
			result.Warnings = append(result.Warnings, "could not use "+string(input))
		},
		"warning quoting an amount": func(input []byte, result *connector.ParseResult) {
			if strings.Contains(string(input), "-1250000") {
				result.Warnings = append(result.Warnings, "rounded -1250000")
			}
		},
		"warning quoting a description": func(_ []byte, result *connector.ParseResult) {
			for _, r := range result.Records {
				result.Warnings = append(result.Warnings, "odd text: "+r.Description)
			}
		},
		"wrong correction target": each(func(r *connector.Record) {
			if r.CorrectionAction != "" {
				r.CorrectsExternalID = "t-9"
			}
		}),
		"wrong corrected amount": each(func(r *connector.Record) {
			if r.CorrectionAction != "" {
				r.Amount.Microunits--
			}
		}),
		"correction without its own id": each(func(r *connector.Record) {
			if r.CorrectionAction != "" {
				r.ExternalID = ""
			}
		}),
		"damaged good row beside a bad one": func(_ []byte, result *connector.ParseResult) {
			if len(result.RowErrors) > 0 {
				result.Records[0].Amount.Microunits = 0
			}
		},
		"wrong row error number": func(_ []byte, result *connector.ParseResult) {
			for i := range result.RowErrors {
				result.RowErrors[i].RowNumber++
			}
		},
		"invented balance": func(_ []byte, result *connector.ParseResult) {
			result.Statement = &connector.StatementMetadata{ClosingBalance: &ledger.Money{Currency: "USD"}}
		},
		"row error quoting the input": func(input []byte, result *connector.ParseResult) {
			for i := range result.RowErrors {
				result.RowErrors[i].Reason = string(input)
			}
		},
	} {
		if connectortest.Check(suite(damage)) == nil {
			t.Errorf("%s: the suite passed it", name)
		}
	}

	undeclared := suite(nil)
	undeclared.Connector = broken{undeclared: true}
	if connectortest.Check(undeclared) == nil {
		t.Error("corrections without the capability: the suite passed it")
	}
	short := suite(nil)
	short.Source = firstPageOnly{}
	if connectortest.Check(short) == nil {
		t.Error("dropped pages: the suite passed it")
	}
}
