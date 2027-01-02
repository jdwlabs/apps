package main

import (
	"regexp"
	"strings"
)

// The model's step never reaches a post; it goes to the ticket. What is left is
// a field that describes and advises all the same, which this refuses. It is a
// second line of defence, not a proof.

const changeVerbs = `(?:(?:re-?)?(?:start|boot|deploy|sync|create|apply)|stop|halt|shut ?down|recycle|kick|revive|wake|respawn|bounce|kill|` +
	`terminate|scale|delete|remove|rm|destroy|purge|wipe|drop|reset|restore|revert|roll ?(?:back|out)|patch|drain|(?:un)?cordon|` +
	`upgrade|downgrade|rebuild|reinstall|uninstall|install|enable|disable|run|execute|resume|pause|suspend|trigger|force|` +
	`promote|migrate|resize|increase|raise|set|turn|switch|bring|fix|clear|flush|move|replace)`

const changing = `(?:(?:re-?)?(?:starting|booting|deploying|syncing|creating|applying)|stopping|halting|shutting|recycling|kicking|` +
	`reviving|waking|respawning|bouncing|killing|scaling|deleting|removing|purging|wiping|resetting|restoring|rolling|patching|draining|` +
	`increasing|dropping|running|restarting)`

const nounToken = `[\w/-]+(?:\.[\w-]+)*`

const clauseStart = `(?:^\W*|[.;:,!?]\s*|\s[-–—]\s*|\b(?:then|and|so|please|kindly)\s+)`

var (
	// Where a reader sees one thing end and the next begin.
	breaks = regexp.MustCompile(`[()\[\]{}<>|\n\v\f\r\x{85}\x{2028}\x{2029}•—–]`)

	toolCommand = regexp.MustCompile(`(?i)\b(?:(?:kubectl|talosctl|helm|argocd|flux|terraform|systemctl|docker|vault)\s+(?:-\S+\s+(?:[^-\s]\S*\s+)?)*` +
		`(?:app (?:sync|delete)|kv (?:put|delete)|exec|edit|set|annotate|label|compose|write|reconcile|` + changeVerbs + `)\b|rm\s+-)`)
	advice = regexp.MustCompile(`(?i)(?:` + clauseStart + changeVerbs + `\b|` +
		`\b(?:fix is|should|must|needs?)\b[^.;]{0,40}?\bto\s+` + changeVerbs + `\b|\b(?:should|must)\s+` + changeVerbs + `\b|` +
		`\b` + changing + `\b[^.;]{0,60}?\b(?:fix(?:es)?|helps?)\b|` +
		`\b(?:try|consider|recommend|suggest)\s+(?:to\s+` + changeVerbs + `|` + changing + `)\b|\byou could\s+` + changeVerbs + `\b|` +
		clauseStart + `(?:power|turn|switch)\s+(?:on|off)\b)`)

	// A change word reads as a noun only before "of", "from" or "to <version>"
	// with what happened right after it: "Drain of node-2 evicted the replica".
	nounUse = regexp.MustCompile(`(?i)\b` + changeVerbs +
		`(\s+(?:(?:of|from)\s+(?:(?:the|a|an|its|this)\s+)?((?:` + nounToken + `\s+){1,2})|to\s+(?:v\d+(?:\.\d+)*|\d+(?:\.\d+)+)\s+)` +
		`(?:broke|failed|caused|evicted|removed|stopped|ran)(?:\s*(?:$|[.;!?,])|\s+(?:the|a|an|its|this|their|out of|with|because)\b))`)
	// Words that turn the noun phrase back into the object of a command.
	notANoun = regexp.MustCompile(`(?i)(?:^|\s)(?:that|which|who|whose|where|all|any|every|each|and|or|then|so|the|it|them|we|you)(?:\s|$)`)

	markdownLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	guardMarks   = strings.NewReplacer("`", "", "*", "", "_", "", "~", "", "|", "", "[", "", "]", "", "(", "", ")", "")

	// Something that is meant to be running and is not.
	switchedOff = regexp.MustCompile(`(?i)\b(?:scaled? (?:down )?to (?:0|zero)|(?:0|zero|no) (?:replicas|pods|endpoints|instances)|` +
		`not running|(?:is|are|was|went) (?:down|off|offline|stopped)|offline|(?:switched|turned|powered|shut) (?:off|down)|` +
		`unreachable|not reachable|cannot (?:join|connect|be reached)|can't (?:join|connect)|not responding|does not answer|stopped)\b`)
	offAlertName = regexp.MustCompile(`(?:Down|Unreachable|Offline|Absent|NotReady|Missing)$`)
)

// guardForms are the two ways advises reads a field, both without the marks that
// hid a verb from the filter while the post still showed it: with brackets, bars
// and line breaks ignored, and with each of them ending a sentence.
func guardForms(s string) []string {
	s = markdownLink.ReplaceAllString(s, "$1")
	return []string{guardMarks.Replace(plain(s)), guardMarks.Replace(plain(breaks.ReplaceAllString(s, ". ")))}
}

// advises reports whether a field meant to describe tells the reader to change
// something. "The pod was deleted" describes; "delete the pod" advises. Where it
// cannot tell, it says yes.
func advises(text string) bool {
	for _, form := range guardForms(text) {
		described := nounUse.ReplaceAllStringFunc(form, func(m string) string {
			parts := nounUse.FindStringSubmatch(m)
			if notANoun.MatchString(strings.TrimSpace(parts[2])) {
				return m
			}
			return parts[1]
		})
		if toolCommand.MatchString(form) || advice.MatchString(described) {
			return true
		}
	}
	return false
}

// off reports whether the alert is about something not running, by its own name
// and the rule's words.
func off(a Alert) bool {
	return offAlertName.MatchString(a.Name()) || switchedOff.MatchString(a.Annotations["summary"])
}
