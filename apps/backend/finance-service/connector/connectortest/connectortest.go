// Package connectortest is the suite every connector must pass.
package connectortest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"apps/backend/finance-service/connector"
	"apps/backend/finance-service/ingest"
	"apps/backend/finance-service/ledger"
)

// Suite is a connector with made-up fixtures for it.
type Suite struct {
	Connector connector.Connector
	Profile   connector.Profile
	// Valid is an input of several rows with no bad one. Expected and Statement
	// are exactly what it must parse to.
	Valid     []byte
	Expected  []connector.Record
	Statement *connector.StatementMetadata
	// BadRow has one good row, read as BadRowExpected, and one bad row, number
	// BadRowNumber, containing BadValue.
	BadRow         []byte
	BadRowExpected connector.Record
	BadRowNumber   int
	BadValue       string
	// Fatal is an input that cannot be read at all.
	Fatal []byte
	// Replacement and Deletion, with their records, are required when the
	// capability is declared.
	Replacement         []byte
	ExpectedReplacement []connector.Record
	Deletion            []byte
	ExpectedDeletion    []connector.Record
	// Source is set for a connector that pulls. Slow is the same source
	// answering no sooner than a second.
	Source connector.Source
	Slow   connector.Source
	// PulledRows counts the rows on all of Source's pages together.
	PulledRows int
}

type check struct {
	name string
	run  func() error
}

func (s Suite) checks() []check {
	checks := []check{
		{"describes itself", s.describes},
		{"reads every value", s.reads},
		{"repeats exactly", s.repeats},
		{"rejects a bad row alone", s.badRow},
		{"fails as a whole", s.fatal},
		{"stops when cancelled", s.cancelled},
	}
	for _, c := range []struct {
		name       string
		capability connector.Capability
		action     connector.CorrectionAction
		input      []byte
		want       []connector.Record
	}{
		{"reports corrections", connector.Replacements, connector.ActionReplace,
			s.Replacement, s.ExpectedReplacement},
		{"reports deletions", connector.Deletions, connector.ActionDelete, s.Deletion, s.ExpectedDeletion},
	} {
		if c.input != nil || slices.Contains(s.Connector.Describe().Capabilities, c.capability) {
			checks = append(checks, check{c.name, func() error { return s.correction(c.action, c.input, c.want) }})
		}
	}
	if s.Source != nil {
		checks = append(checks, check{"pages to an end", s.pages}, check{"gives up on a slow source", s.slow})
	}
	return checks
}

// Run checks the contract.
func Run(t *testing.T, s Suite) {
	t.Helper()
	for _, c := range s.checks() {
		t.Run(c.name, func(t *testing.T) {
			if err := c.run(); err != nil {
				t.Error(err)
			}
		})
	}
}

// Check is Run without a test to fail: it returns every way the contract is
// broken, or nil.
func Check(s Suite) error {
	var problems []error
	for _, c := range s.checks() {
		if err := c.run(); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", c.name, err))
		}
	}
	return errors.Join(problems...)
}

var capabilities = map[connector.CorrectionAction]connector.Capability{
	connector.ActionReplace: connector.Replacements,
	connector.ActionDelete:  connector.Deletions,
}

// parse also holds every result to the rules that apply to any input.
func (s Suite) parse(input []byte) (connector.ParseResult, error) {
	result, err := s.Connector.Parse(context.Background(), input, s.Profile)
	if err != nil {
		return result, fmt.Errorf("parse: %w", err)
	}
	rows := map[int]bool{}
	var problems []error
	for _, r := range result.Records {
		if r.RowNumber <= 0 || rows[r.RowNumber] {
			problems = append(problems, fmt.Errorf("row %d: row numbers must be positive and unique", r.RowNumber))
		}
		rows[r.RowNumber] = true
		if reason := ingest.Invalid(r); reason != "" {
			problems = append(problems, fmt.Errorf("row %d: %s", r.RowNumber, reason))
		}
		if capability, ok := capabilities[r.CorrectionAction]; ok &&
			!slices.Contains(s.Connector.Describe().Capabilities, capability) {
			problems = append(problems, fmt.Errorf("row %d: %q is not a declared capability", r.RowNumber, capability))
		}
	}
	messages := slices.Clone(result.Warnings)
	for _, e := range result.RowErrors {
		if e.RowNumber <= 0 || e.Reason == "" {
			problems = append(problems, errors.New("a row error needs a row number and a reason"))
		}
		messages = append(messages, e.Reason)
	}
	problems = append(problems, s.quotes(input, result.Records, messages...))
	return result, errors.Join(problems...)
}

// quotes fails a message that repeats part of the input: a known value, or any
// run of it that carries a digit, as amounts, dates and numbers do.
func (s Suite) quotes(input []byte, records []connector.Record, messages ...string) error {
	private := strings.FieldsFunc(string(input), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '.'
	})
	private = slices.DeleteFunc(private, func(v string) bool {
		return len(v) < 4 || !strings.ContainsFunc(v, unicode.IsDigit)
	})
	private = append(private, s.BadValue)
	for _, r := range slices.Concat(s.Expected, records) {
		private = append(private, r.SourceAccountRef, r.ExternalID, r.CorrectsExternalID, r.Description, r.Merchant)
	}
	for _, message := range messages {
		for _, value := range private {
			if len(value) >= 3 && bytes.Contains(input, []byte(value)) && strings.Contains(message, value) {
				return errors.New("a warning or error quotes the input")
			}
		}
	}
	return nil
}

func (s Suite) describes() error {
	d := s.Connector.Describe()
	if d.Name == "" || d.Version == "" || len(d.Formats) == 0 {
		return fmt.Errorf("incomplete description: %+v", d)
	}
	return nil
}

func (s Suite) reads() error {
	if len(s.Expected) < 2 {
		return errors.New("the suite needs several expected records")
	}
	result, err := s.parse(s.Valid)
	if err != nil {
		return err
	}
	if len(result.RowErrors) != 0 || len(result.Records) != len(s.Expected) {
		return fmt.Errorf("got %d records and %d row errors, want %d records",
			len(result.Records), len(result.RowErrors), len(s.Expected))
	}
	if !reflect.DeepEqual(result.Statement, s.Statement) {
		return fmt.Errorf("statement:\n got %+v\nwant %+v", result.Statement, s.Statement)
	}
	return same(result.Records, s.Expected)
}

func same(got, want []connector.Record) error {
	if len(got) != len(want) {
		return fmt.Errorf("got %d records, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			return fmt.Errorf("record %d:\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}
	return nil
}

const testSource = "test-institution"

func accounts(records []connector.Record) map[string]ledger.Account {
	mapping := map[string]ledger.Account{}
	for _, r := range records {
		mapping[r.SourceAccountRef] = ledger.Account{
			ID:       ledger.AccountID("test-" + r.SourceAccountRef),
			Currency: r.Amount.Currency,
		}
	}
	return mapping
}

func (s Suite) repeats() error {
	input := bytes.Clone(s.Valid)
	first, err := s.parse(input)
	if err != nil {
		return err
	}
	second, err := s.parse(input)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(first, second) {
		return errors.New("the same input parsed differently")
	}
	if !bytes.Equal(input, s.Valid) {
		return errors.New("parsing changed the input")
	}

	store := ledger.NewMemoryStore()
	request := ingest.Request{
		Connector: s.Connector.Describe(),
		Profile:   s.Profile,
		Source:    testSource,
		Accounts:  accounts(first.Records),
		Parts:     []ingest.Part{{Digest: ingest.Digest(input), Result: first}},
	}
	for run := range 2 {
		report, err := ingest.Commit(context.Background(), store, request)
		if err != nil {
			return fmt.Errorf("commit: %w", err)
		}
		if len(report.RowErrors) != 0 || (run == 1 && report.Accepted+report.Held != 0) {
			return fmt.Errorf("run %d: %+v", run, report)
		}
	}
	return nil
}

func (s Suite) badRow() error {
	result, err := s.parse(s.BadRow)
	if err != nil {
		return err
	}
	if len(result.Records) != 1 || len(result.RowErrors) != 1 {
		return fmt.Errorf("got %d records and %d row errors, want one of each",
			len(result.Records), len(result.RowErrors))
	}
	if got := result.RowErrors[0].RowNumber; got != s.BadRowNumber {
		return fmt.Errorf("the row error names row %d, want %d", got, s.BadRowNumber)
	}
	return same(result.Records, []connector.Record{s.BadRowExpected})
}

func (s Suite) fatal() error {
	result, err := s.Connector.Parse(context.Background(), s.Fatal, s.Profile)
	if err == nil {
		return errors.New("no error for an unreadable input")
	}
	if !reflect.DeepEqual(result, connector.ParseResult{}) {
		return errors.New("a fatal error came with partial results")
	}
	return s.quotes(s.Fatal, nil, err.Error())
}

func (s Suite) correction(action connector.CorrectionAction, input []byte, want []connector.Record) error {
	result, err := s.parse(input)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(result.Records, func(r connector.Record) bool {
		return r.CorrectionAction == action && r.CorrectsExternalID != ""
	}) {
		return fmt.Errorf("no record asks to %s an earlier one", action)
	}
	if len(result.RowErrors) != 0 {
		return fmt.Errorf("got %d row errors", len(result.RowErrors))
	}
	return same(result.Records, want)
}

func (s Suite) cancelled() error {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Connector.Parse(ctx, s.Valid, s.Profile); !errors.Is(err, context.Canceled) {
		return fmt.Errorf("parse returned %v", err)
	}
	if s.Source != nil {
		if _, err := s.Source.Fetch(ctx, ""); !errors.Is(err, context.Canceled) {
			return fmt.Errorf("fetch returned %v", err)
		}
	}
	return nil
}

func (s Suite) pages() error {
	ctx := context.Background()
	seen := map[string]bool{"": true}
	cursor := ""
	rows := 0
	for {
		page, err := s.Source.Fetch(ctx, cursor)
		if err != nil {
			return fmt.Errorf("fetch: %w", err)
		}
		again, err := s.Source.Fetch(ctx, cursor)
		if err != nil || !reflect.DeepEqual(page, again) {
			return fmt.Errorf("a page changed between fetches: %v", err)
		}
		result, err := s.parse(page.Data)
		if err != nil {
			return err
		}
		rows += len(result.Records) + len(result.RowErrors)
		if page.Next == "" {
			break
		}
		if seen[page.Next] || len(seen) > 100 {
			return errors.New("the fixture source does not end")
		}
		seen[page.Next], cursor = true, page.Next
	}
	if rows != s.PulledRows {
		return fmt.Errorf("the pages hold %d rows, want %d", rows, s.PulledRows)
	}
	if _, err := s.Source.Fetch(ctx, "no-such-cursor"); err == nil {
		return errors.New("an unknown cursor was accepted")
	}
	return nil
}

func (s Suite) slow() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	store := ledger.NewMemoryStore()
	started := time.Now()
	_, err := ingest.Pull(ctx, store, s.Connector, s.Slow, ingest.Request{Profile: s.Profile, Source: testSource})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 500*time.Millisecond {
		return fmt.Errorf("after %s: %v", time.Since(started), err)
	}
	if state, _ := store.View(context.Background()); len(state.Batches) != 0 {
		return errors.New("a timed-out pull left a batch")
	}
	return nil
}
