package ledger

import "time"

type AccountID string

// Account is known by a nickname chosen by its user. It deliberately has no
// field for an account number.
type Account struct {
	ID       AccountID
	Nickname string
	Kind     string
	Currency string
	Active   bool
}

type Status string

const (
	StatusPending Status = "pending"
	StatusPosted  Status = "posted"
	StatusVoid    Status = "void"
)

// SourceRow identifies one row of one input, which is the only identity a row
// without an external id has.
type SourceRow struct {
	// Digest is of the whole input; the input itself is never kept.
	Digest    string
	Row       int
	AccountID AccountID
}

// Reading is what one source row said.
type Reading struct {
	Status             Status
	Date               Date
	Amount             Money
	Description        string
	ExternalID         string
	CorrectsExternalID string
	Action             string
}

type Transaction struct {
	ID             string
	AccountID      AccountID
	Status         Status
	AuthorizedDate Date
	PostedDate     Date
	Amount         Money
	Description    string
	Merchant       string
	// Source is the institution the data came from, not the connector that
	// read it.
	// Source and ExternalID with AccountID are what keep one transaction from
	// being counted twice. An external id is only unique within its account.
	Source     string
	ExternalID string
	Row        SourceRow
	BatchID    string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// EffectiveDate is the posted date, or the authorized one while pending.
func (t Transaction) EffectiveDate() Date {
	if t.PostedDate != "" {
		return t.PostedDate
	}
	return t.AuthorizedDate
}

type ReviewReason string

const (
	// ReviewDuplicate is a row without an external id that looks like one
	// already imported.
	ReviewDuplicate ReviewReason = "possible duplicate"
	// ReviewConflict is an external id reused with different content.
	ReviewConflict ReviewReason = "conflict"
	// ReviewCorrection asks to replace or delete an earlier transaction.
	ReviewCorrection ReviewReason = "correction"
)

// ReviewItem is held out of every total until a person decides it.
type ReviewItem struct {
	Reason             ReviewReason
	Proposed           Transaction
	CorrectsExternalID string
	Action             string
}

// Batch records one import, with the versions that produced it.
type Batch struct {
	ID               string
	Connector        string
	ConnectorVersion string
	ProfileVersion   string
	Source           string
	CompletedAt      time.Time
	Accepted         int
	Rejected         int
}
