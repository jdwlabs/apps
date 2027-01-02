package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

type DiscordNotifier struct {
	webhookURL  string
	jiraBaseURL string
	hc          *http.Client
	tenants     tenantLookup // nil leaves notices unmarked
}

type discordOption func(*DiscordNotifier)

// withDiscordTenants marks each notice with its alert's tenant color.
func withDiscordTenants(t tenantLookup) discordOption {
	return func(d *DiscordNotifier) { d.tenants = t }
}

func NewDiscordNotifier(webhookURL, jiraBaseURL string, hc *http.Client, opts ...discordOption) *DiscordNotifier {
	if hc == nil {
		hc = http.DefaultClient
	}
	d := &DiscordNotifier{webhookURL: webhookURL, jiraBaseURL: jiraBaseURL, hc: hc}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

type discordEmbed struct {
	Title       string              `json:"title,omitempty"`
	URL         string              `json:"url,omitempty"`
	Description string              `json:"description"`
	Color       int                 `json:"color"`
	Fields      []discordEmbedField `json:"fields,omitempty"`
	Timestamp   string              `json:"timestamp,omitempty"`
}

type discordEmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline"`
}

const (
	colorRed    = 0xE74C3C
	colorOrange = 0xF39C12
	colorGray   = 0x95A5A6
	colorGreen  = 0x2ECC71
)

// Discord's embed limits, counted in characters. The total covers title,
// description and every field name and value, across all embeds of a message.
const (
	maxEmbedTitle       = 256
	maxEmbedDescription = 4096
	maxEmbedFieldValue  = 1024
	maxEmbedTotal       = 6000
)

const codeFence = "```"

// embedColor picks red/orange/gray by severity; a resolved alert is always
// green regardless of severity, since it's good news rather than still-bad.
func embedColor(a Alert) int {
	if a.Status == statusResolved {
		return colorGreen
	}
	switch a.Severity() {
	case "critical":
		return colorRed
	case "warning":
		return colorOrange
	default:
		return colorGray
	}
}

// embedTitle leads with the alert state so a feed of embeds reads firing
// versus cleared without opening each one.
func embedTitle(a Alert) string {
	prefix := "🔥 FIRING"
	if a.Status == statusResolved {
		prefix = "✅ RESOLVED"
	}
	return truncate(prefix+" · "+oneLine(a.Name()), maxEmbedTitle)
}

// buildEmbeds renders the alert's embed and, when its tenant is known, a
// one-line embed below it in the tenant's color. An embed has a single color
// and the alert's own already says how bad it is; jdwillmsen's red on it would
// read as critical, and on a resolved alert as still firing.
func (d *DiscordNotifier) buildEmbeds(a Alert, an Analysis, issue IssueKey, pr *PRLink) []discordEmbed {
	if d.tenants != nil {
		if b, ok := d.tenants.TenantOf(a); ok {
			tag := discordEmbed{Description: truncate("Tenant: **"+b.Name+"**", maxEmbedTitle), Color: b.Color}
			budget := maxEmbedTotal - utf8.RuneCountInString(tag.Description)
			return []discordEmbed{d.buildEmbedWithin(budget, a, an, issue, pr), tag}
		}
	}
	return []discordEmbed{d.buildEmbed(a, an, issue, pr)}
}

func (d *DiscordNotifier) buildEmbed(a Alert, an Analysis, issue IssueKey, pr *PRLink) discordEmbed {
	return d.buildEmbedWithin(maxEmbedTotal, a, an, issue, pr)
}

// postEmbed carries a Post with no title or fields, which would put labels in
// front of the sentence the reader needs.
func (d *DiscordNotifier) postEmbed(a Alert, post Post, issue IssueKey, pr *PRLink) discordEmbed {
	link := noTicket
	if issue != "" {
		link = fmt.Sprintf("Ticket: [%s](%s/browse/%s)", issue, d.jiraBaseURL, issue)
	}
	color := embedColor(a)
	if post.DataLoss {
		// The alert stopping is no good news while the data may be gone.
		firing := a
		firing.Status = statusFiring
		color = embedColor(firing)
	}
	return discordEmbed{Description: post.text(a, link, pr), Color: color}
}

func (d *DiscordNotifier) buildEmbedWithin(total int, a Alert, an Analysis, issue IssueKey, pr *PRLink) discordEmbed {
	if an.Post != nil {
		return d.postEmbed(a, *an.Post, issue, pr)
	}
	e := discordEmbed{
		Title: embedTitle(a),
		Color: embedColor(a),
	}
	if issue != "" {
		e.URL = fmt.Sprintf("%s/browse/%s", d.jiraBaseURL, issue)
	}
	if ns := a.Namespace(); ns != "" {
		e.Fields = append(e.Fields, discordEmbedField{Name: "Namespace", Value: truncate(discordText(ns), maxEmbedFieldValue), Inline: true})
	}
	if sev := a.Severity(); sev != "" {
		e.Fields = append(e.Fields, discordEmbedField{Name: "Severity", Value: truncate(discordText(sev), maxEmbedFieldValue), Inline: true})
	}
	if issue != "" {
		e.Fields = append(e.Fields, discordEmbedField{
			Name:  "Jira",
			Value: truncate(fmt.Sprintf("[%s](%s/browse/%s)", issue, d.jiraBaseURL, issue), maxEmbedFieldValue),
		})
	}
	if _, err := time.Parse(time.RFC3339, a.StartsAt); err == nil {
		e.Timestamp = a.StartsAt
	}

	// The description gets whatever the total leaves after the title and
	// fields, never more than its own cap.
	used := utf8.RuneCountInString(e.Title)
	for _, f := range e.Fields {
		used += utf8.RuneCountInString(f.Name) + utf8.RuneCountInString(f.Value)
	}
	budget := min(maxEmbedDescription, total-used)
	e.Description = truncateMarkdown(tablesToCodeBlocks(an.RootCause), budget, issue)
	return e
}

func (d *DiscordNotifier) Notify(ctx context.Context, a Alert, an Analysis, issue IssueKey, pr *PRLink, _ *Patch) error {
	embeds := d.buildEmbeds(a, an, issue, pr)
	// Alert and model text must never ping anyone.
	body, _ := json.Marshal(map[string]any{"embeds": embeds, "allowed_mentions": map[string]any{"parse": []string{}}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.webhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("discord: status %d", resp.StatusCode)
	}
	return nil
}

// discordMarkup escapes what Discord turns into links, mentions or formatting. A
// bare URL is linked too, so its scheme is broken up. A cut after a backslash
// is harmless: the escape then applies to the ellipsis.
var discordMarkup = strings.NewReplacer(
	`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`,
	"[", `\[`, "<", `\<`, "@", `\@`, "://", `\://`,
)

// discordText renders untrusted text as one line that reads as written.
func discordText(s string) string { return discordMarkup.Replace(oneLine(s)) }

// truncate shortens s to at most n characters, appending an ellipsis. It cuts
// on rune boundaries: slicing bytes can split a multibyte character, and
// Discord rejects the whole request for invalid UTF-8.
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:max(n-1, 0)]) + "…"
}

// truncateMarkdown fits markdown into n characters, cutting at a paragraph
// (else line) boundary so a section is not sliced mid-sentence, and says where
// the rest lives. A code fence left open by the cut is closed so the pointer
// does not render as code.
func truncateMarkdown(s string, n int, issue IssueKey) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	pointer := "\n\n…truncated"
	if issue != "" {
		pointer = fmt.Sprintf("\n\n…continued in Jira %s", issue)
	}
	closer := "\n" + codeFence
	avail := n - utf8.RuneCountInString(pointer) - utf8.RuneCountInString(closer)
	if avail <= 0 {
		return truncate(s, n)
	}
	cut := string([]rune(s)[:avail])
	// A boundary near the start would throw away most of the budget to save a
	// few characters of an unbroken line, so only honour one past a third.
	floor := len(cut) / 3
	if i := strings.LastIndex(cut, "\n\n"); i >= floor {
		cut = cut[:i]
	} else if i := strings.LastIndex(cut, "\n"); i >= floor {
		cut = cut[:i]
	}
	cut = strings.TrimRight(cut, " \t\n")
	if fenceOpen(cut) {
		cut += closer
	}
	return cut + pointer
}

// fenceOpen reports whether s ends inside a code fence.
func fenceOpen(s string) bool {
	open := false
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), codeFence) {
			open = !open
		}
	}
	return open
}

// tablesToCodeBlocks rewrites markdown tables as aligned monospace fences,
// because embeds render pipes literally. Tables inside existing code fences are
// left alone.
func tablesToCodeBlocks(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(strings.TrimSpace(line), codeFence) {
			inFence = !inFence
		}
		if inFence || !isTableRow(line) || i+1 >= len(lines) || !isTableSeparator(lines[i+1]) {
			out = append(out, line)
			continue
		}
		rows := [][]string{splitTableRow(line)}
		i += 2
		for ; i < len(lines) && isTableRow(lines[i]); i++ {
			rows = append(rows, splitTableRow(lines[i]))
		}
		i--
		out = append(out, renderTable(rows))
	}
	return strings.Join(out, "\n")
}

func isTableRow(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "|") && strings.Count(t, "|") >= 2
}

func isTableSeparator(line string) bool {
	if !isTableRow(line) {
		return false
	}
	for _, c := range splitTableRow(line) {
		if c == "" || strings.Trim(c, "-: ") != "" {
			return false
		}
	}
	return true
}

func splitTableRow(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimSuffix(strings.TrimPrefix(t, "|"), "|")
	cells := strings.Split(t, "|")
	// Emphasis and code markers would show literally inside a fence.
	strip := strings.NewReplacer("**", "", "__", "", "`", "")
	for i, c := range cells {
		cells[i] = strip.Replace(strings.TrimSpace(c))
	}
	return cells
}

// maxTableCell keeps one long cell from forcing a table wider than a phone
// screen, where a fence scrolls rather than wraps.
const maxTableCell = 48

func renderTable(rows [][]string) string {
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	widths := make([]int, cols)
	for ri, r := range rows {
		for ci := range r {
			rows[ri][ci] = truncate(r[ci], maxTableCell)
			widths[ci] = max(widths[ci], utf8.RuneCountInString(rows[ri][ci]))
		}
	}
	ruleWidth := 2 * max(cols-1, 0)
	for _, w := range widths {
		ruleWidth += w
	}
	var b strings.Builder
	b.WriteString(codeFence + "\n")
	for ri, r := range rows {
		var line strings.Builder
		for ci := range cols {
			cell := ""
			if ci < len(r) {
				cell = r[ci]
			}
			line.WriteString(cell)
			if ci < cols-1 {
				line.WriteString(strings.Repeat(" ", widths[ci]-utf8.RuneCountInString(cell)) + "  ")
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " ") + "\n")
		if ri == 0 {
			b.WriteString(strings.Repeat("-", ruleWidth) + "\n")
		}
	}
	b.WriteString(codeFence)
	return b.String()
}
