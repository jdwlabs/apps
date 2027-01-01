package ingest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"

	"apps/backend/finance-service/connector"
	"apps/backend/finance-service/ledger"
)

// line is one row of a made-up file: which real transaction it is, and what the
// file itself says about it.
type line struct {
	real    int
	pending bool
}

type content struct {
	date   ledger.Date
	amount int64
}

func contentOf(t ledger.Transaction) content {
	return content{t.EffectiveDate(), t.Amount.Microunits}
}

// Real transactions draw from few dates and amounts, so some are twins.
// Negative indexes are corrections of the real transaction they point back to.
func randomImports(t *testing.T, seed uint64) {
	t.Helper()
	random := rand.New(rand.NewPCG(seed, 0))
	store := ledger.NewMemoryStore()

	reals := make([]content, 2+random.IntN(6))
	twins := map[content]int{}
	for i := range reals {
		reals[i] = content{ledger.Date(fmt.Sprintf("2000-01-0%d", 1+random.IntN(3))), int64(-1 - random.IntN(4))}
		twins[reals[i]]++
	}
	// A correction's new content is its own, and a plain copy of it appears only
	// once the correction itself has been imported.
	corrected := map[int]bool{}
	correctedContent := func(real int) content { return content{reals[real].date, int64(-100 - real)} }

	var files [][]line
	for step := range 12 {
		var pages [][]line
		if len(files) > 0 && random.IntN(3) == 0 {
			pages = [][]line{files[random.IntN(len(files))]}
		} else {
			for range 1 + random.IntN(3) {
				var page []line
				for _, i := range random.Perm(len(reals))[:random.IntN(len(reals)+1)] {
					page = append(page, line{real: i, pending: random.IntN(5) == 0})
				}
				if random.IntN(4) == 0 {
					page = append(page, line{real: -1 - random.IntN(len(reals))})
				}
				pages = append(pages, page)
				files = append(files, page)
			}
			if random.IntN(6) == 0 {
				pages = append(pages, pages[0])
			}
		}

		var parts []Part
		rows := 0
		idChance := random.IntN(3)
		hasID := func() bool { return random.IntN(2) < idChance }
		for _, page := range pages {
			var records []connector.Record
			number, stride := 1+random.IntN(3), 1+random.IntN(2)
			for _, l := range page {
				real, status := l.real, ledger.StatusPosted
				if l.pending {
					status = ledger.StatusPending
				}
				var c content
				id := ""
				var corrects string
				var action connector.CorrectionAction
				switch {
				case real < 0:
					real = -1 - real
					c = correctedContent(real)
					corrects, action = fmt.Sprintf("t%d", real), connector.ActionReplace
					if hasID() {
						id = fmt.Sprintf("c%d", real)
					}
				case corrected[real] && random.IntN(4) == 0:
					c = correctedContent(real)
					if hasID() {
						id = fmt.Sprintf("c%d", real)
					}
				default:
					c = reals[real]
					if hasID() {
						id = fmt.Sprintf("t%d", real)
					}
				}
				r := record(number, id, status, c.amount)
				if r.PostedDate != "" {
					r.PostedDate = c.date
				} else {
					r.AuthorizedDate = c.date
				}
				r.CorrectsExternalID, r.CorrectionAction = corrects, action
				records = append(records, r)
				number += stride
			}
			rows += len(records)
			parts = append(parts, Part{Digest: fmt.Sprint(page), Result: connector.ParseResult{Records: records}})
		}

		report, err := Commit(context.Background(), store, Request{
			Source: "made-up-bank", Accounts: testAccounts, Parts: parts,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, page := range pages {
			for _, l := range page {
				if l.real < 0 {
					corrected[-1-l.real] = true
				}
			}
		}

		state := view(t, store)
		where := fmt.Sprintf("seed %d, import %d", seed, step)
		if report.Accepted+report.Held+report.Skipped != rows || len(report.RowErrors) != 0 {
			t.Fatalf("%s: %d rows reported as %+v", where, rows, report)
		}

		accepted, present, ids := map[content]int{}, map[content]int{}, map[string]bool{}
		for _, tx := range state.Transactions {
			present[contentOf(tx)]++
			if tx.Status == ledger.StatusPosted {
				accepted[contentOf(tx)]++
			}
			if tx.ExternalID != "" && ids[tx.ExternalID] {
				t.Fatalf("%s: id %s is accepted twice", where, tx.ExternalID)
			}
			ids[tx.ExternalID] = true
		}
		for _, held := range state.Review {
			present[contentOf(held.Proposed)]++
		}
		for c, n := range accepted {
			// A correction's content never happened as its own, so it counts never.
			if n > twins[c] {
				t.Fatalf("%s: %+v counts %d times, and happened %d times", where, c, n, twins[c])
			}
		}
		for _, part := range parts {
			sent := map[content]int{}
			for _, r := range part.Result.Records {
				sent[contentOf(ledger.Transaction{
					PostedDate: r.PostedDate, AuthorizedDate: r.AuthorizedDate, Amount: r.Amount,
				})]++
			}
			for c, n := range sent {
				// Twins listed together must all survive, not just one of them.
				if present[c] < min(n, max(twins[c], 1)) {
					t.Fatalf("%s: %+v was sent %d times and is kept %d times", where, c, n, present[c])
				}
			}
		}
	}
}

func TestNoMixOfImportsCountsTwiceOrLosesARow(t *testing.T) {
	for seed := range uint64(3000) {
		randomImports(t, seed)
	}
}
