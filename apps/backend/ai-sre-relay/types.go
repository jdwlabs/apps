package main

// Alert statuses the relay acts on. Alertmanager also sends other values
// (notably "suppressed") that mean neither "investigate" nor "the condition
// cleared", so they are matched explicitly rather than by negation.
const (
	statusFiring   = "firing"
	statusResolved = "resolved"
)

// Alert is one alert from an Alertmanager v4 webhook.
type Alert struct {
	Fingerprint string            `json:"fingerprint"`
	Status      string            `json:"status"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    string            `json:"startsAt"`
	// EndsAt on a resolved notification is when the condition actually
	// cleared, which can be well before the relay is told about it.
	EndsAt string `json:"endsAt"`

	// Siblings are firing alerts the webhook collapsed into this one because
	// they describe the same incident. They are not investigated, but each
	// shares this alert's ticket, so the pipeline tracks them against it.
	Siblings []Alert `json:"-"`
}

func (a Alert) Name() string      { return a.Labels["alertname"] }
func (a Alert) Namespace() string { return a.Labels["namespace"] }
func (a Alert) Severity() string  { return a.Labels["severity"] }

// Analysis is Holmes' prose root-cause output and the live reads behind it.
type Analysis struct {
	RootCause string // full markdown analysis
	Evidence  []ToolEvidence
	// Failed marks a report that the investigation produced nothing: RootCause
	// then holds the alert's facts, and a ticket is told so only once.
	Failed bool
	// Noteworthy marks a failed report that carries news the ticket must get
	// even though it already knows the investigation is failing.
	Noteworthy bool
	// Short is the model's answer for a person in a hurry, if it gave one.
	Short *shortAnswer
	// Post, when set, is sent to Discord instead of RootCause.
	Post *Post
}

// Patch is a machine-readable, single-file remediation proposal.
type Patch struct {
	Repo       string  `json:"repo"`        // "owner/name"
	FilePath   string  `json:"file_path"`   // path within repo
	NewContent string  `json:"new_content"` // full new file contents
	Rationale  string  `json:"rationale"`
	Confidence float64 `json:"confidence"` // 0..1
	// Verification is the model's citation of the live read showing the
	// defect; OpenPR refuses a proposal without a valid one.
	Verification *Verification `json:"verification,omitempty"`
	// Evidence is attached by the relay from the investigation, never decoded
	// from model output, so the model cannot supply the reads it cites.
	Evidence []ToolEvidence `json:"-"`
}

// IssueKey is a Jira issue identifier, e.g. "ABC-123".
type IssueKey string

// PRLink is a rendered GitHub pull request URL.
type PRLink string
