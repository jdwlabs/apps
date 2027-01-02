package main

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
)

// askFormat is a file of its own so the evaluation asks the same question.
//
//go:embed ask.txt
var askFormat string

// shortAnswer is the part of an investigation written for a person in a hurry.
type shortAnswer struct {
	Problem    string `json:"problem"`
	Affected   string `json:"affected"`
	Cause      string `json:"cause"`
	Confidence string `json:"confidence"`
	Evidence   string `json:"evidence"`
	Unknown    string `json:"unknown"`
	NextStep   string `json:"next_step"`
}

// splitShort and ticketText are mirrored in eval/evaluate.py; change both together.

var summaryBlock = regexp.MustCompile("(?s)<summary>\\s*(?:```(?:json)?\\s*)?(\\{.*?\\})\\s*(?:```\\s*)?</summary>")

// splitShort takes the short answer out of a reply. Without a readable one the
// reply is returned unchanged, so nothing the model said is lost.
func splitShort(s string) (*shortAnswer, string) {
	m := summaryBlock.FindStringSubmatchIndex(s)
	if m == nil {
		return nil, s
	}
	var short shortAnswer
	if err := json.Unmarshal([]byte(s[m[2]:m[3]]), &short); err != nil {
		return nil, s
	}
	for _, f := range []*string{&short.Problem, &short.Affected, &short.Cause, &short.Confidence, &short.Evidence, &short.Unknown, &short.NextStep} {
		*f = stripToolOutput(*f)
		*f = trimLines(orphanToolCallMarkup.ReplaceAllString(toolCallMarkup.ReplaceAllString(*f, ""), ""))
	}
	rest := arrange(s[:m[0]], s[m[1]:])
	if short == (shortAnswer{}) {
		return nil, rest
	}
	return &short, rest
}

// trimLines is oneLine for each line. The breaks stay until the advice filter
// has read them.
func trimLines(s string) string {
	var lines []string
	for _, line := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune("\n\v\f\r\u0085\u2028\u2029", r) }) {
		if line = oneLine(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// horizontalRules are the lines a model puts around its parts.
var horizontalRules = regexp.MustCompile(`^(?:\s*-{3,}[ \t]*(?:\n|$))+|(?:\n[ \t]*-{3,}\s*)+$`)

// arrange puts the report, which was asked for after the block, ahead of what
// the model said to itself before it. Left where it was, that talk would follow
// the short answer on the ticket and read as part of it. A reply whose report
// came first keeps its order.
func arrange(before, after string) string {
	trim := func(s string) string {
		return strings.TrimSpace(horizontalRules.ReplaceAllString(strings.TrimSpace(s), ""))
	}
	before, after = trim(before), trim(after)
	var kept []string
	for _, p := range paragraphBreak.Split(before, -1) {
		if !isFillerParagraph(p, leadingFiller) {
			kept = append(kept, p)
		}
	}
	before = strings.Join(kept, "\n\n")
	switch {
	case before == "":
		return after
	case len(after) < len(before):
		return before + "\n\n" + after
	}
	return after + "\n\n" + notesHeading + "\n\n" + before
}

const (
	notesHeading  = "## Notes written before the answer"
	reportHeading = "## Full report"
)

// underHeading keeps a report that opens without one from reading as part of
// what stands above it.
func underHeading(report string) string {
	if report == "" || strings.HasPrefix(report, "#") {
		return report
	}
	return reportHeading + "\n\n" + report
}

// ticketText writes the short answer at the head of the ticket's report, which
// would otherwise lose what the post leaves out. The suggested step is kept
// apart, so that it does not read as one of the findings.
func (s shortAnswer) ticketText() string {
	var b strings.Builder
	b.WriteString("## Summary\n")
	for _, f := range [][2]string{
		{"Problem", s.Problem}, {"Affected", s.Affected}, {"Cause", s.Cause},
		{"How sure", s.Confidence}, {"Evidence", s.Evidence},
		{"Could not find out", s.Unknown},
	} {
		if f[1] != "" {
			b.WriteString("\n- " + f[0] + ": " + oneLine(f[1]))
		}
	}
	if !nothing(s.NextStep) {
		b.WriteString("\n\n## The AI's suggestion (not checked)\n\n" + oneLine(s.NextStep))
	}
	return b.String()
}
