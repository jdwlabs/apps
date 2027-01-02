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

const clauseStart = `(?:^\W*|[.;:,]\s*|\s[-–—]\s*|\b(?:then|and|so|please|kindly)\s+)`

var (
	toolCommand = regexp.MustCompile(`(?i)\b(?:(?:kubectl|talosctl|helm|argocd|flux|terraform|systemctl|docker|vault)\s+(?:-\S+\s+(?:[^-\s]\S*\s+)?)*` +
		`(?:app (?:sync|delete)|kv (?:put|delete)|exec|edit|set|annotate|label|compose|write|reconcile|` + changeVerbs + `)\b|rm\s+-)`)
	advice = regexp.MustCompile(`(?i)(?:` + clauseStart + changeVerbs + `\b|` +
		`\b(?:fix is|should|must|needs?)\b[^.;]{0,40}?\bto\s+` + changeVerbs + `\b|\b(?:should|must)\s+` + changeVerbs + `\b|` +
		`\b` + changing + `\b[^.;]{0,60}?\b(?:fix(?:es)?|helps?)\b|` +
		`\b(?:try|consider|recommend|suggest)\s+(?:to\s+` + changeVerbs + `|` + changing + `)\b|\byou could\s+` + changeVerbs + `\b|` +
		clauseStart + `(?:power|turn|switch)\s+(?:on|off)\b)`)

	// Noun uses of those verbs: "restart loop", "restore job", "increase in".
	nounUse = regexp.MustCompile(`(?i)\b(?:` + changeVerbs + `|start-up)\s+(?:loop|job|jobs|storm|count|rate|cycle|failure|error|backoff|window)\b|\b(?:increase|drop)\s+in\b|\b(?:re)?(?:start|run|set)\s+of\b|\bstart-up\b`)

	markdownLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	guardMarks   = strings.NewReplacer("`", "", "*", "", "_", "", "~", "", "|", "", "[", "", "]", "", "(", "", ")", "")

	// Something that is meant to be running and is not.
	switchedOff = regexp.MustCompile(`(?i)\b(?:scaled? (?:down )?to (?:0|zero)|(?:0|zero|no) (?:replicas|pods|endpoints|instances)|` +
		`not running|(?:is|are|was|went) (?:down|off|offline|stopped)|offline|(?:switched|turned|powered|shut) (?:off|down)|` +
		`unreachable|not reachable|cannot (?:join|connect|be reached)|can't (?:join|connect)|not responding|does not answer|stopped)\b`)
	offAlertName = regexp.MustCompile(`(?:Down|Unreachable|Offline|Absent|NotReady|Missing)$`)
)

// guardText is the form advises reads: one line, then without the marks that
// hid a verb from the filter while the post still showed it.
func guardText(s string) string {
	s = markdownLink.ReplaceAllString(plain(s), "$1")
	return guardMarks.Replace(s)
}

// advises reports whether a field meant to describe tells the reader to change
// something. "The pod was deleted" describes; "delete the pod" advises.
func advises(text string) bool {
	text = nounUse.ReplaceAllString(guardText(text), " ")
	return toolCommand.MatchString(text) || advice.MatchString(text)
}

// off reports whether the alert is about something not running, by its own name
// and the rule's words.
func off(a Alert) bool {
	return offAlertName.MatchString(a.Name()) || switchedOff.MatchString(a.Annotations["summary"])
}
