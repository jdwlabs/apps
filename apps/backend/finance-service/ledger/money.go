// Package ledger holds the normalised records every connector feeds, and the
// store they are kept in.
package ledger

import (
	"errors"
	"math"
	"time"
)

// Money is an amount in micro-units (millionths of the major unit), so that
// sub-cent costs stay exact and no amount is ever a floating-point number.
// Positive is money into an account, negative is money out.
type Money struct {
	Microunits int64
	// Currency is an ISO 4217 code.
	Currency string
}

var (
	ErrCurrencyMismatch = errors.New("amounts are in different currencies")
	ErrOverflow         = errors.New("the amount is out of range")
)

// Add refuses to combine currencies: a cross-currency total needs a dated rate.
func (m Money) Add(other Money) (Money, error) {
	if m.Currency != other.Currency {
		return Money{}, ErrCurrencyMismatch
	}
	if (other.Microunits > 0 && m.Microunits > math.MaxInt64-other.Microunits) ||
		(other.Microunits < 0 && m.Microunits < math.MinInt64-other.Microunits) {
		return Money{}, ErrOverflow
	}
	return Money{Microunits: m.Microunits + other.Microunits, Currency: m.Currency}, nil
}

// ValidCurrency checks the shape of a code, not that ISO 4217 assigns it.
func ValidCurrency(code string) bool {
	if len(code) != 3 {
		return false
	}
	for _, r := range code {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// Date is a calendar date as YYYY-MM-DD. Statements name days, not instants, so
// giving one a time zone would invent information.
type Date string

func (d Date) Valid() bool {
	_, err := time.Parse(time.DateOnly, string(d))
	return err == nil
}
