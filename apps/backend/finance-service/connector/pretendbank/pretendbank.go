// Package pretendbank is a connector to a bank that does not exist. Its data is
// made up and fixed, and it makes no network call.
package pretendbank

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"apps/backend/finance-service/connector"
	"apps/backend/finance-service/ledger"
)

// AccountRef is the one account the pretend data belongs to.
const AccountRef = "pretend-checking"

var (
	ErrUnreadable    = errors.New("the input is not a pretend statement")
	ErrUnknownCursor = errors.New("the cursor is unknown")
)

var pages = map[string]connector.Page{
	"": {Next: "2", Data: []byte(`[
		{"id":"pb-1","status":"posted","date":"2000-01-03","micros":-12500000,"currency":"USD","description":"Pretend Grocer"},
		{"id":"pb-2","status":"posted","date":"2000-01-04","micros":100000000,"currency":"USD","description":"Pretend Payer"},
		{"status":"posted","date":"2000-01-05","micros":-3000000,"currency":"USD","description":"Pretend Cafe"},
		{"status":"posted","date":"2000-01-05","micros":-3000000,"currency":"USD","description":"Pretend Cafe"}
	]`)},
	"2": {Next: "3", Data: []byte(`[
		{"id":"pb-1","status":"posted","date":"2000-01-03","micros":-12500000,"currency":"USD","description":"Pretend Grocer"},
		{"id":"pb-3","status":"pending","date":"2000-01-06","micros":-20000000,"currency":"USD","description":"Pretend Garage"}
	]`)},
	"3": {Data: []byte(`[
		{"id":"pb-3","status":"posted","date":"2000-01-07","micros":-21000000,"currency":"USD","description":"Pretend Garage"},
		{"id":"pb-4","status":"posted","date":"2000-01-03","micros":-12000000,"currency":"USD","description":"Pretend Grocer","corrects":"pb-1","action":"replace"},
		{"id":"pb-5","status":"void","date":"2000-01-04","micros":0,"currency":"USD","description":"Pretend Payer","corrects":"pb-2","action":"delete"}
	]`)},
}

type row struct {
	ID          string                     `json:"id"`
	Status      ledger.Status              `json:"status"`
	Date        ledger.Date                `json:"date"`
	Micros      *int64                     `json:"micros"`
	Currency    string                     `json:"currency"`
	Description string                     `json:"description"`
	Corrects    string                     `json:"corrects"`
	Action      connector.CorrectionAction `json:"action"`
}

// Bank implements both connector.Connector and connector.Source.
type Bank struct {
	// Delay makes every fetch slow, to exercise deadlines.
	Delay time.Duration
}

func (Bank) Describe() connector.Description {
	return connector.Description{
		Name:         "pretend-bank",
		Version:      "1",
		Formats:      []string{"json"},
		Capabilities: []connector.Capability{connector.Replacements, connector.Deletions},
	}
}

func (b Bank) Fetch(ctx context.Context, cursor string) (connector.Page, error) {
	select {
	case <-ctx.Done():
		return connector.Page{}, ctx.Err()
	case <-time.After(b.Delay):
	}
	page, ok := pages[cursor]
	if !ok {
		return connector.Page{}, ErrUnknownCursor
	}
	return page, ctx.Err()
}

func (Bank) Parse(ctx context.Context, input []byte, _ connector.Profile) (connector.ParseResult, error) {
	if err := ctx.Err(); err != nil {
		return connector.ParseResult{}, err
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(input, &raw); err != nil {
		// The decoder's message can quote the input, so it is dropped.
		return connector.ParseResult{}, ErrUnreadable
	}
	var result connector.ParseResult
	for i, message := range raw {
		var r row
		number := i + 1
		if err := json.Unmarshal(message, &r); err != nil || r.Micros == nil || !r.Date.Valid() {
			result.RowErrors = append(result.RowErrors,
				connector.RowError{RowNumber: number, Reason: "the row cannot be read"})
			continue
		}
		record := connector.Record{
			SourceAccountRef:   AccountRef,
			ExternalID:         r.ID,
			Status:             r.Status,
			Amount:             ledger.Money{Microunits: *r.Micros, Currency: r.Currency},
			Description:        r.Description,
			RowNumber:          number,
			CorrectsExternalID: r.Corrects,
			CorrectionAction:   r.Action,
		}
		if r.Status == ledger.StatusPending {
			record.AuthorizedDate = r.Date
		} else {
			record.PostedDate = r.Date
		}
		result.Records = append(result.Records, record)
	}
	return result, nil
}
