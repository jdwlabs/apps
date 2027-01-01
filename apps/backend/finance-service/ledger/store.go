package ledger

import (
	"context"
	"maps"
	"slices"
	"sync"
)

// State is everything the ledger holds.
type State struct {
	Transactions []Transaction
	Review       []ReviewItem
	Batches      []Batch
	// Rows are what each source row has read as, rejected rows aside. One row
	// can read differently when its input is imported again.
	Rows map[SourceRow][]Reading
}

func (s State) clone() State {
	return State{
		Transactions: slices.Clone(s.Transactions),
		Review:       slices.Clone(s.Review),
		Batches:      slices.Clone(s.Batches),
		Rows:         maps.Clone(s.Rows),
	}
}

// Store keeps the ledger. Update is all or nothing: a change that returns an
// error leaves no trace.
type Store interface {
	Update(ctx context.Context, change func(*State) error) error
	View(ctx context.Context) (State, error)
}

// MemoryStore is the only Store so far. Nothing survives a restart, which suits
// a service that must not hold real data yet.
type MemoryStore struct {
	mu    sync.Mutex
	state State
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{state: State{Rows: map[SourceRow][]Reading{}}}
}

func (m *MemoryStore) Update(ctx context.Context, change func(*State) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.state.clone()
	if err := change(&next); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.state = next
	return nil
}

func (m *MemoryStore) View(ctx context.Context) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.clone(), ctx.Err()
}

// PostedTotals sums posted transactions per currency. Pending ones are
// provisional and void ones never happened.
func PostedTotals(transactions []Transaction) (map[string]Money, error) {
	totals := map[string]Money{}
	for _, t := range transactions {
		if t.Status != StatusPosted {
			continue
		}
		total, ok := totals[t.Amount.Currency]
		if !ok {
			total = Money{Currency: t.Amount.Currency}
		}
		total, err := total.Add(t.Amount)
		if err != nil {
			return nil, err
		}
		totals[t.Amount.Currency] = total
	}
	return totals, nil
}
