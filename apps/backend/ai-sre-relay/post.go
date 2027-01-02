package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// maxPostRunes is what a person reads at a glance.
const maxPostRunes = 600

// What each field of a short answer may take. ask.txt states the same numbers,
// chosen so that an answer using all of them still fits maxPostRunes.
const (
	maxProblem  = 85
	maxAffected = 50
	maxCause    = 110
	maxUnknown  = 60
)

// Bounds for the parts the relay takes from an alert itself. A longer
// annotation is left out, never cut.
const (
	maxFallbackProblem = 160
	maxFallbackName    = 60
	maxFallbackAction  = 220
	maxFallbackURL     = 150
	maxResolvedLine    = 300
)

// Post is a Discord message written for a person who is not in the details.
type Post struct {
	Short *shortAnswer
	// Growth is the note about lost data still growing.
	Growth string
	// Ended is set when the alert resolved while it was being investigated.
	Ended bool
	// Lost marks a data-loss alert, which nothing ever counts as over.
	Lost bool
	// Unsaved is set when the ticket could not take the report.
	Unsaved bool
	// HasReport is set when the investigation wrote a report, even if the
	// short form is missing.
	HasReport bool
	// Failed is set when the investigation itself failed. FailReason is one
	// of the relay's own short classes, never raw error text.
	Failed     bool
	FailReason string
	// AllClear and DataLoss are the two posts about a resolve. At is when.
	AllClear, DataLoss bool
	At                 time.Time
}

var (
	// Also the forms Discord or a mail reader turns into a link without "://".
	urlInText = regexp.MustCompile(`(?i)\b(?:[a-z][a-z0-9+.-]*://|mailto:|www\.|discord(?:app)?\.(?:gg|com/invite)/)\S+`)
	// The IPv6 form needs three colons or a "::", so that times stay.
	addressInText = regexp.MustCompile(`(?i)\b(?:\d{1,3}(?:\.\d{1,3}){3}(?::\d+|/\d+)?|[0-9a-f]{1,4}(?::[0-9a-f]{1,4}){3,7}|[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*::(?:[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*)?)`)
)

// hostInText is a host with its port, or a name that only resolves inside.
var hostInText = regexp.MustCompile(`(?i)\b(?:[a-z][a-z0-9-]*(?:\.[a-z0-9-]+)*:\d{2,5}|[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:svc|cluster\.local|local|lan|internal))\b(?::\d+)?`)

// plain makes untrusted text one line without links, addresses or the invisible
// characters that reorder or hide what is read.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, oneLine(s))
	s = urlInText.ReplaceAllString(s, "(link)")
	return hostInText.ReplaceAllString(addressInText.ReplaceAllString(s, "(address)"), "(address)")
}

// annotation returns an alert annotation as one safe sentence, or "" when it is
// missing or longer than limit.
func annotation(a Alert, name string, limit int) string {
	s := sentence(a.Annotations[name])
	if utf8.RuneCountInString(s) > limit {
		return ""
	}
	return s
}

// runbookURL is a web address with nothing Discord reads as markup, on a named
// host. It is posted bare, so the reader sees where it goes.
var runbookURL = regexp.MustCompile(`^https?://[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}(?:[/?#][A-Za-z0-9._~/%#?=&+-]*)?$`)

func safeURL(u string) bool { return len(u) <= maxFallbackURL && runbookURL.MatchString(u) }

func runbook(a Alert) string {
	if u := a.Annotations["runbook_url"]; safeURL(u) {
		return u
	}
	return ""
}

// shorten fits s into limit characters, ending it at a word.
func shorten(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	cut := string(runes[:max(limit-1, 0)])
	if runes[len([]rune(cut))] != ' ' {
		if i := strings.LastIndexByte(cut, ' '); i > 0 {
			cut = cut[:i]
		}
	}
	return strings.TrimRight(cut, " ,;:.-") + "…"
}

// field prepares one of the model's fields for a post.
func field(s string, limit int) string { return discordMarkup.Replace(shorten(plain(s), limit)) }

// sentence makes untrusted text safe to post and ends it like a sentence.
func sentence(s string) string { return ended(plain(s)) }

// fieldSentence is sentence within a field's limit.
func fieldSentence(s string, limit int) string { return ended(shorten(plain(s), limit)) }

func ended(s string) string {
	if s != "" && !strings.HasSuffix(s, "…") && !strings.ContainsAny(s[len(s)-1:], ".!?") {
		s += "."
	}
	return discordMarkup.Replace(s)
}

// ruleText is sentence for the rule's own step, which also keeps the web
// addresses that a runbook may have.
func ruleText(s string) string {
	// Private-use runes hold each kept address through the cleaning.
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Co, r) {
			return -1
		}
		return r
	}, s)
	var kept []string
	s = urlInText.ReplaceAllStringFunc(s, func(m string) string {
		u := strings.TrimRight(m, `.,;:!?)]>"'`)
		if !safeURL(u) {
			return "(link)" + m[len(u):]
		}
		kept = append(kept, u)
		return string(rune(0xE000+len(kept)-1)) + m[len(u):]
	})
	s = sentence(s)
	for i, u := range kept {
		s = strings.Replace(s, string(rune(0xE000+i)), u, 1)
	}
	return s
}

// levelWord matches the level words and colors of the alert notifications.
func levelWord(a Alert) string {
	switch a.Severity() {
	case "critical":
		return "🔴 CRITICAL"
	case "warning":
		return "🟡 WARNING"
	case "info":
		return "🔵 INFO"
	default:
		return "⚪ ALERT"
	}
}

func alertName(a Alert) string {
	return discordText(truncate(plain(a.Name()), maxFallbackName))
}

// objectOf names the alert's object from its labels, or nothing.
func objectOf(a Alert) string {
	var object string
	for _, name := range []string{"pod", "statefulset", "deployment", "daemonset", "job_name", "persistentvolumeclaim", "node", "nodename", "name", "job", "instance"} {
		v := a.Labels[name]
		// An exporter's job and an address name no object a reader knows.
		exporter := name == "job" && (strings.Contains(v, "kube-state-metrics") || strings.Contains(v, "node-exporter") || v == "kubelet")
		address := name == "instance" && (addressInText.MatchString(v) || hostInText.MatchString(v))
		if v != "" && !exporter && !address {
			object = v
			break
		}
	}
	short := func(s string) string { return discordText(truncate(plain(s), maxFallbackName)) }
	switch ns := a.Namespace(); {
	case object != "" && ns != "":
		return short(object) + " (" + short(ns) + ")"
	case object != "":
		return short(object)
	case ns != "":
		return short(ns)
	default:
		return ""
	}
}

// where is the post's line about the program concerned.
func where(a Alert) string {
	if o := objectOf(a); o != "" {
		return "Where: " + o
	}
	return ""
}

func (s *shortAnswer) complete() bool {
	return s != nil && s.Problem != "" && s.Affected != "" && s.Cause != "" && knownConfidence(s.Confidence)
}

func knownConfidence(confidence string) bool {
	switch strings.ToLower(confidence) {
	case "high", "medium", "low":
		return true
	}
	return false
}

// causeLead keeps a cause from reading as a fact: most have not been the whole
// truth.
const causeLead = "Probable cause (AI): "

const (
	notKnown = `(?:not (?:yet )?(?:found|known|determined|identified|established|clear|certain)|(?:could not|cannot|can't) be (?:found|determined|identified|established)|unknown|unclear|undetermined)`
	isOrWas  = `(?:(?:is|was|remains|could not be|cannot be|can't be) )?(?:still )?`
)

// causeUnknown matches a cause that says there is none. "The secret was not
// found", "an unknown process" and "Cannot find secret x" are causes.
var causeUnknown = regexp.MustCompile(`(?i)(?:^\W*(?:(?:the )?(?:root )?cause )?` + isOrWas + `(?:` + notKnown + `|none|n/a)\s*(?:$|[.:;,(]|(?:in|from|by|yet|with|after)\b)|` +
	`\bcause ` + isOrWas + notKnown + `\b|^\W*no (?:(?:root|clear|obvious) )?cause\b|` +
	`^\W*(?:i )?(?:could not|cannot|can't) find (?:the )?(?:root )?cause\b|` +
	`^\W*(?:i )?(?:could not|cannot|can't) (?:determine|identify|tell)\b)`)

// peopleWords mark an "affected" that names people, not a program.
var peopleWords = regexp.MustCompile(`(?i)\b(?:everybody|everyone|anyone|nobody|people|persons?|users?|players?|customers?|visitors?|members?|you|owner)\b`)

// The only steps a post takes that no rule author wrote. The two that name the
// model's suggestion are cut after their first sentence when no ticket holds it.
const (
	checkWork  = "Next: check whether planned work is running."
	leaveIt    = "Next: nothing for you, the agents decide."
	noAnswer   = "Next: nothing for you, the agents look at it by hand."
	askAgent   = "Next: please ask an agent to look at this. There is no ticket, so nobody else will."
	andSuggest = " If not, the ticket has the AI's suggestion."
	suggested  = " The AI's suggestion is on the ticket."
	fullTicket = "\nThe report could not be saved to the ticket."
	// Said in place of a step too long for a post.
	actionOnTicket  = "read this rule's first step on the ticket. It is too long for a post."
	actionInRunbook = "open the runbook. This rule's first step is too long for a post."
	actionAsk       = "ask an agent for this rule's first step. It is too long for a post."
	actionWarns     = "do not act yet. This rule's first step has warnings too long for a post; ask an agent for it."
	actionCut       = " (This step is cut short here.)"
	causeOnTicket   = "Cause: see the ticket."
	causeUnshown    = "No cause shown here: the AI's text could not be checked."
	orAskAgent      = " If not, ask an agent to look at this: there is no ticket, so nobody else will."
	noShort         = "The AI gave no short answer."
	reportThere     = " Its report is on the ticket."
	noUsable        = "The AI gave no usable answer."
)

// nothing reports whether the model filled a field with a word for no content.
func nothing(s string) bool {
	switch strings.ToLower(strings.Trim(oneLine(s), " .")) {
	case "", "none", "nothing", "n/a", "not found", "unknown":
		return true
	}
	return false
}

// text renders the post. link is the ticket line and is never shortened.
func (p Post) text(a Alert, link string, pr *PRLink) string {
	onTicket := !p.Unsaved && link != noTicket
	if p.Unsaved {
		link += fullTicket
	}
	switch {
	case p.AllClear:
		return shorten(p.resolved(a), maxPostRunes-utf8.RuneCountInString(link)-1) + " " + link
	case p.DataLoss:
		lines := []string{levelWord(a) + ": " + alertName(a) + " stopped alerting, but the data may not be back."}
		if w := where(a); w != "" {
			lines = append(lines, w)
		}
		return fit(append(lines, "Next: check that the data is restored, then close the ticket."), link)
	}
	if p.Short.complete() {
		// The detail goes first when escapes or a long note take the room.
		short := *p.Short
		dropWho, dropDoubt := false, false
		for _, drop := range []func(){
			func() { short.Unknown = "" },
			func() { dropDoubt = true },
			func() { dropWho = true },
			nil,
		} {
			out := p.report(a, pr, &short, onTicket, link == noTicket, fallbackParts{}, dropWho, dropDoubt)
			if n := runes(out, link); n <= maxPostRunes || drop == nil {
				return fit(out, link)
			}
			drop()
		}
	}
	// Whole annotations are given up, the least needed first, until it fits.
	use := fallbackParts{summary: true, runbook: true}
	for _, drop := range []*bool{&use.summary, &use.runbook} {
		if out := p.report(a, pr, nil, onTicket, link == noTicket, use, false, false); runes(out, link) <= maxPostRunes {
			return fit(out, link)
		}
		*drop = false
	}
	return fit(p.report(a, pr, nil, onTicket, link == noTicket, use, false, false), link)
}

// resolved is the all-clear without its ticket.
func (p Post) resolved(a Alert) string {
	var lasted string
	if start, err := time.Parse(time.RFC3339, a.StartsAt); err == nil && p.At.After(start) {
		lasted = " (lasted " + spoken(p.At.Sub(start)) + ")"
	}
	object := objectOf(a)
	text := annotation(a, "resolved_summary", maxResolvedLine)
	if text == "" {
		what := annotation(a, "summary", maxResolvedLine)
		if what == "" {
			what = ended(alertName(a))
		}
		text = "Over: " + what
	}
	if object != "" {
		text += " Where: " + object + "."
	}
	return "🟢 " + text + lasted
}

func runes(lines []string, link string) int {
	return utf8.RuneCountInString(strings.Join(append(lines[:len(lines):len(lines)], link), "\n"))
}

// fit joins a post's lines and its ticket line within maxPostRunes by
// shortening the longest line at a word. A line that holds an address stays.
func fit(lines []string, link string) string {
	for over := runes(lines, link) - maxPostRunes; over > 0; over = runes(lines, link) - maxPostRunes {
		longest, length := -1, 20
		for i, line := range lines {
			// A step cut short could say the opposite of what its author wrote.
			if n := utf8.RuneCountInString(line); n > length && !strings.Contains(line, "://") && !strings.HasPrefix(line, "Next: ") &&
				!strings.HasPrefix(line, "It stopped alerting") && !strings.HasPrefix(line, "It ended by itself") {
				longest, length = i, n
			}
		}
		if longest < 0 {
			break
		}
		lines[longest] = shorten(lines[longest], max(length-over, 20))
	}
	return strings.Join(append(lines, link), "\n")
}

// fallbackParts are the annotations a post without a short answer uses.
type fallbackParts struct{ summary, runbook bool }

// report lays out an investigation's post; a nil short builds it from the
// alert alone, with the parts of it that use allows. onTicket says the ticket
// holds the report. The ticket line is not among the lines returned.
func (p Post) report(a Alert, pr *PRLink, short *shortAnswer, onTicket, noTicket bool, use fallbackParts, dropWho, dropDoubt bool) []string {
	var problem, who, unknown, next string
	var found []string
	if short == nil {
		problem, who = p.fromAlert(a, use.summary), where(a)
		switch {
		case p.Failed:
			reason := p.FailReason
			if reason == "" {
				reason = "no answer"
			}
			found = []string{"The investigation failed: " + reason + "."}
		case p.HasReport && onTicket:
			found = []string{noShort + reportThere}
		case p.HasReport:
			found = []string{noShort}
		default:
			found = []string{noUsable}
		}
		next = noAnswer
	} else {
		// A rule with a step of its own has a headline written for the reader too,
		// and the alert notification shows the same one.
		written := a.Annotations["action"] != "" && annotation(a, "summary", maxFallbackProblem) != ""
		if written || advises(short.Problem) {
			problem = p.fromAlert(a, true)
		} else {
			problem = fieldSentence(short.Problem, maxProblem)
		}
		if !dropWho {
			switch {
			case peopleWords.MatchString(short.Affected) && !advises(short.Affected):
				who = "Affected: " + field(short.Affected, maxAffected)
			case where(a) != "":
				who = where(a)
			case !nothing(short.Affected) && !advises(short.Affected):
				who = "Where: " + field(short.Affected, maxAffected)
			}
		}
		switch {
		case causeUnknown.MatchString(oneLine(short.Cause)):
			found = []string{"Cause not found."}
		case advises(short.Cause) && onTicket:
			found = []string{causeOnTicket}
		case advises(short.Cause):
			found = []string{causeUnshown}
		default:
			found = []string{causeLead + fieldSentence(short.Cause, maxCause)}
			if !dropDoubt && !strings.EqualFold(short.Confidence, "high") {
				found = append(found, "The AI is not sure about this cause.")
			}
		}
		if !nothing(short.Unknown) && !advises(short.Unknown) {
			unknown = "Could not find out: " + fieldSentence(short.Unknown, maxUnknown)
		}
		next = leaveIt
		more := suggested
		if off(a) {
			next, more = checkWork, andSuggest
		}
		if onTicket && !nothing(short.NextStep) {
			next += more
		}
	}
	next = p.nextStep(a, next, pr, onTicket, noTicket)
	var lines []string
	for _, line := range append([]string{levelWord(a) + ": " + problem, p.Growth, who}, append(found, unknown, next)...) {
		if line != "" {
			lines = append(lines, line)
		}
	}
	tooLong := actionTooLong(a)
	if u := runbook(a); u != "" && ((short == nil && use.runbook) || tooLong) {
		lines = append(lines, "Runbook: "+u)
	}
	return lines
}

func actionTooLong(a Alert) bool {
	return utf8.RuneCountInString(ruleText(a.Annotations["action"])) > maxFallbackAction
}

// actionStep is the rule's own step as a post says it, or "" without one. A step
// is pointed at where it can be read whole, and cut only when it cannot be.
func actionStep(a Alert, onTicket bool) string {
	switch {
	case !actionTooLong(a):
		return ruleText(a.Annotations["action"])
	case onTicket:
		return actionOnTicket
	case runbook(a) != "":
		return actionInRunbook
	default:
		return cutAction(a.Annotations["action"])
	}
}

// actionNote is the part of a ticket that holds a step no post can.
func actionNote(a Alert) string {
	if !actionTooLong(a) {
		return ""
	}
	return "This alert rule's first step:\n" + strings.TrimSpace(a.Annotations["action"])
}

var (
	sentenceEnd = regexp.MustCompile(`[.!?]+\s+`)
	warningWord = regexp.MustCompile(`(?i)\b(?:do not|don['’]?t|never|must not|mustn['’]?t|should not|shouldn['’]?t|cannot|can['’]t|avoid)\b`)
	// A full stop after one of these does not end a sentence.
	abbreviation = regexp.MustCompile(`(?i)\b(?:e\.g|i\.e|etc|vs)\.\s+$`)
)

// sentences splits at punctuation only: a rule may wrap a warning over two
// lines, and half of it could say the opposite.
func sentences(s string) []string {
	s = oneLine(s)
	var out []string
	start := 0
	for _, m := range sentenceEnd.FindAllStringIndex(s, -1) {
		next, _ := utf8.DecodeRuneInString(s[m[1]:])
		if unicode.IsLower(next) || abbreviation.MatchString(s[:m[1]]) {
			continue
		}
		out, start = append(out, s[start:m[1]]), m[1]
	}
	return append(out, s[start:])
}

// cutAction keeps the opening sentences that fit and every warning, wherever it
// stands.
func cutAction(action string) string {
	all := sentences(action)
	room := maxFallbackAction
	warns := make([]bool, len(all))
	for i, s := range all {
		if warns[i] = warningWord.MatchString(s); warns[i] {
			room -= utf8.RuneCountInString(ruleText(s)) + 1
		}
	}
	if room < 0 {
		return actionWarns
	}
	var kept []string
	opening := true
	for i, s := range all {
		s = ruleText(s)
		if !warns[i] {
			n := utf8.RuneCountInString(s) + 1
			if !opening || n > room {
				opening = false
				continue
			}
			room -= n
		}
		kept = append(kept, s)
	}
	if len(kept) == 0 {
		return actionAsk
	}
	return strings.Join(kept, " ") + actionCut
}

// fromAlert says what is wrong in the rule author's words, or by name.
func (p Post) fromAlert(a Alert, useSummary bool) string {
	if useSummary {
		if s := annotation(a, "summary", maxFallbackProblem); s != "" {
			return s
		}
	}
	if p.Ended {
		return "The alert " + alertName(a) + " fired."
	}
	return "The alert " + alertName(a) + " is firing."
}

// nextStep settles the step against what the relay itself knows. The rule's
// action is never dropped while there is something left to do.
func (p Post) nextStep(a Alert, next string, pr *PRLink, onTicket, noTicket bool) string {
	step := actionStep(a, onTicket)
	if step != "" {
		next = "Next: " + step
	}
	var fix string
	if pr != nil {
		fix = " A fix is proposed: " + string(*pr)
	}

	// Lost data stays lost when its alert stops, so the check is always asked.
	if p.Lost {
		switch {
		case step != "":
			full := step + " Then check that the data is restored." + fix
			if p.Ended {
				return "It stopped alerting, but the data may still be lost. " + capital(full)
			}
			return "Next: " + full
		case pr != nil:
			return "Next: check that the data is restored, and review the fix: " + string(*pr)
		case p.Ended:
			return "It stopped alerting, but check that the data is restored."
		default:
			return "Next: check that the data is restored."
		}
	}
	switch {
	case pr != nil && step != "":
		next += fix
	case pr != nil:
		next = "Next: review the proposed fix: " + string(*pr)
	}
	switch {
	case p.Ended && pr != nil:
		return "It ended by itself. " + next
	case p.Ended:
		return "Nothing to do, it ended by itself."
	}
	if noTicket && step == "" && pr == nil {
		if off(a) {
			return checkWork + orAskAgent
		}
		return askAgent
	}
	return next
}

func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

const noTicket = "No ticket could be written."

// spoken renders a duration the way a person says it.
func spoken(d time.Duration) string {
	count := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch minutes := int(d / time.Minute); {
	case minutes < 1:
		return "less than a minute"
	case minutes < 60:
		return count(minutes, "minute")
	case minutes < 48*60:
		out := count(minutes/60, "hour")
		if m := minutes % 60; m > 0 {
			out += " " + count(m, "minute")
		}
		return out
	default:
		return count(minutes/(24*60), "day")
	}
}
