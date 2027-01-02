package main

import (
	"encoding/json"
	"regexp"
	"strings"
)

// The cleaning below is mirrored in eval/evaluate.py; change both together.

// toolEmbed opens the investigator's placeholder for a tool's result.
var toolEmbed = regexp.MustCompile(`<<\s*\{\s*"type"`)

var embedClose = regexp.MustCompile(`^\s*>>`)

// blockTags is tool traffic some models write as tags around it. A sentence may
// name any of these tags, so an opener alone proves nothing.
var blockTags = []struct{ open, close, unfinished *regexp.Regexp }{
	tagBlock(`<invoke\s+name=[^>]*>`, `</invoke>`),
	tagBlock(`<(?:tool_response|tool_result|tool_output|function_calls|function_results)>`,
		`</(?:tool_response|tool_result|tool_output|function_calls|function_results)>`),
	tagBlock(`<\|tool_calls?(?:_begin)?\|>`, `<\|/tool_calls?\|>|<\|tool_calls?_end\|>`),
}

// tagBlock pairs an opener with its closer. Without one, a block is taken for a
// call only when the opener starts a line and data or another tag follows.
func tagBlock(open, closer string) struct{ open, close, unfinished *regexp.Regexp } {
	return struct{ open, close, unfinished *regexp.Regexp }{
		regexp.MustCompile(open), regexp.MustCompile(closer),
		regexp.MustCompile(`(?m)^[ \t]*(?:` + open + `)\s*[\[{<]`),
	}
}

// toolToken is a line that holds only what is left of that traffic.
var toolToken = regexp.MustCompile(`(?m)^[ \t]*(?:(?:<\|/?tool[a-z_]*\|>[ \t]*)+|\[/?TOOL_CALLS?\][ \t]*[\[{].*)$`)

func cutBlocks(s string) string {
	for _, tag := range blockTags {
		for from := 0; ; {
			c := tag.close.FindStringIndex(s[from:])
			if c == nil {
				break
			}
			start, end := from+c[0], from+c[1]
			// The nearest opener, so that an earlier mention keeps its text.
			openers := tag.open.FindAllStringIndex(s[:start], -1)
			if len(openers) == 0 {
				from = end
				continue
			}
			s = s[:openers[len(openers)-1][0]] + cutMark + s[end:]
			from = 0
		}
		if m := tag.unfinished.FindStringIndex(s); m != nil {
			s = s[:m[0]] + cutMark
		}
	}
	return s
}

// cutEmbeds removes every placeholder. Its JSON is read as JSON, so that a ">>"
// or a line break inside does not end it. One cut off before its end is removed
// up to the end of its line. The mark keeps the line recognisable.
func cutEmbeds(s string) string {
	var b strings.Builder
	for {
		m := toolEmbed.FindStringIndex(s)
		if m == nil {
			b.WriteString(s)
			return b.String()
		}
		brace := m[0] + strings.IndexByte(s[m[0]:], '{')
		var raw json.RawMessage
		dec := json.NewDecoder(strings.NewReader(s[brace:]))
		end := -1
		if dec.Decode(&raw) == nil {
			after := brace + int(dec.InputOffset())
			if c := embedClose.FindStringIndex(s[after:]); c != nil {
				end = after + c[1]
			}
		}
		if end < 0 {
			if end = strings.IndexByte(s[m[0]:], '\n'); end < 0 {
				end = len(s)
			} else {
				end += m[0]
			}
		}
		b.WriteString(s[:m[0]] + cutMark)
		s = s[end:]
	}
}

// cutMark stands where output was removed until the lines have been tidied.
const cutMark = "\x00"

// emptyBullet matches what is left of a list item that held only tool output.
var emptyBullet = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])?\s*$`)

func stripToolOutput(s string) string {
	s = strings.ReplaceAll(s, cutMark, "")
	s = cutEmbeds(cutBlocks(s))
	s = toolToken.ReplaceAllString(s, cutMark)
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, line := range lines {
		cut := strings.ReplaceAll(line, cutMark, "")
		if cut != line && emptyBullet.MatchString(cut) {
			continue
		}
		out = append(out, strings.TrimRight(cut, " \t"))
	}
	return strings.Join(out, "\n")
}
