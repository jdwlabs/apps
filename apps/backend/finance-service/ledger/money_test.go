package ledger

import (
	"errors"
	"math"
	"testing"
)

func TestMoneyAdd(t *testing.T) {
	usd := func(n int64) Money { return Money{Microunits: n, Currency: "USD"} }
	if got, err := usd(5).Add(usd(-7)); err != nil || got != usd(-2) {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := usd(1).Add(Money{Currency: "EUR"}); !errors.Is(err, ErrCurrencyMismatch) {
		t.Errorf("got %v", err)
	}
	for _, pair := range [][2]int64{{math.MaxInt64, 1}, {math.MinInt64, -1}} {
		if _, err := usd(pair[0]).Add(usd(pair[1])); !errors.Is(err, ErrOverflow) {
			t.Errorf("got %v", err)
		}
	}
}

func TestPostedTotalsIgnoreWhatHasNotSettled(t *testing.T) {
	amount := Money{Microunits: 3, Currency: "USD"}
	totals, err := PostedTotals([]Transaction{
		{Status: StatusPosted, Amount: amount},
		{Status: StatusPending, Amount: amount},
		{Status: StatusVoid, Amount: amount},
	})
	if err != nil || totals["USD"] != amount {
		t.Errorf("got %v, %v", totals, err)
	}
}
