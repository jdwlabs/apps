package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func adfPlain(t *testing.T, text string) string {
	t.Helper()
	doc := adfDoc(text)
	content, _ := doc["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("adfDoc content = %#v", doc["content"])
	}
	para, _ := content[0].(map[string]any)
	nodes, _ := para["content"].([]any)
	if len(nodes) != 1 {
		t.Fatalf("adfDoc paragraph = %#v", para)
	}
	node, _ := nodes[0].(map[string]any)
	got, _ := node["text"].(string)
	return got
}

func TestPlainLinksShowsWhereWikiLinksGo(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"bracket label hides an https target", "[safe text|https://example.com/x]", "[ safe text | https://example.com/x]"},
		{"bracket label hides a mailto target", "[safe text|mailto:a@example.com]", "[ safe text | mailto:a@example.com]"},
		{"bracket label hides a scheme-relative target", "[safe text|//example.com/x]", "[ safe text | //example.com/x]"},
		{"bracket label hides a fragment target", "[safe text|#section]", "[ safe text|#section]"},
		{"nested brackets hide an https target", "[[a|https://example.com/x]]", "[ [ a | https://example.com/x]]"},
		{"bare addresses hide the second target", "https://example.com/shown|https://example.com/evil", "https://example.com/shown | https://example.com/evil"},
		{"bracketed addresses hide the second target", "[https://example.com/shown|https://example.com/evil]", "[ https://example.com/shown | https://example.com/evil]"},
		{"http addresses hide the second target", "http://example.com/shown|http://example.com/evil", "http://example.com/shown | http://example.com/evil"},
		{"mailto addresses hide the second target", "mailto:a@example.com|mailto:b@example.com", "mailto:a@example.com | mailto:b@example.com"},
		{"scheme-relative addresses hide the second target", "//example.com/shown|//example.com/evil", "//example.com/shown | //example.com/evil"},
		{"space after the bar still hides a mailto target", "[safe text |mailto:a@example.com]", "[ safe text | mailto:a@example.com]"},
		{"space after the bar still hides a scheme-relative target", "[safe text |//example.com/x]", "[ safe text | //example.com/x]"},
		{"space after the bar still hides a fragment target", "[safe text |#section]", "[ safe text |#section]"},
		{"already spaced https label stays readable", "[ safe text | https://example.com/x]", "[ safe text | https://example.com/x]"},
		{"already spaced mailto label stays readable", "[ safe text|mailto:a@example.com]", "[ safe text | mailto:a@example.com]"},
		{"already spaced address pair stays readable", "[ https://example.com/shown | https://example.com/evil]", "[ https://example.com/shown | https://example.com/evil]"},
		{"inner pipes without a hiding target stay readable", "[ a|b|https://example.com/x]", "[ a|b | https://example.com/x]"},
		{"ordinary pipes stay as written", "cat x|grep y", "cat x|grep y"},
		{"double slashes in a command stay as written", "sed 's|//|/|g'; ls /a//b|head; x //|| y", "sed 's|//|/|g'; ls /a//b|head; x //|| y"},
		{"upper-case mail addresses", "MAILTO:a@example.com|Mailto:b@example.com", "MAILTO:a@example.com | Mailto:b@example.com"},
		{"upper-case and other schemes", "HTTPS://example.com/a|ftp://example.com/b|FILE://x", "HTTPS://example.com/a | ftp://example.com/b | FILE://x"},
		{"tab after the bar", "https://example.com/a |\thttps://example.com/b", "https://example.com/a | https://example.com/b"},
		{"no-break space after the bar", "https://example.com/a |\u00a0https://example.com/b", "https://example.com/a | https://example.com/b"},
		{"address before a word", "https://example.com/a|more", "https://example.com/a | more"},
		{"several forms on one line", "[a|https://example.com/x] b|c [d|mailto:a@example.com]", "[ a | https://example.com/x] b|c [ d | mailto:a@example.com]"},
		{"other letters survive", "[ü|https://example.com/ä] 🔗", "[ ü | https://example.com/ä] 🔗"},
		{"tables stay as written", "| a | b |", "| a | b |"},
		{"brackets without a bar stay as written", "[docs](https://example.com/x)", "[docs](https://example.com/x)"},
		{"bare addresses stay as written", "see https://example.com/x and mailto:a@example.com", "see https://example.com/x and mailto:a@example.com"},
		{"a bar on the next line is not a wiki link", "[safe text\n|https://example.com/x]", "[safe text\n | https://example.com/x]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := adfPlain(t, tc.in)
			if got != tc.want {
				t.Errorf("adfDoc text = %q, want %q", got, tc.want)
			}
			if again := adfPlain(t, got); again != got {
				t.Errorf("second pass = %q, want %q", again, got)
			}
		})
	}
}

func TestPlainLinksCostGrowsWithLength(t *testing.T) {
	for _, unit := range []string{"|", "[", "[|", "a|", "//a|", "https://a|", "[a|https://b"} {
		in := strings.Repeat(unit, 400_000/len(unit))
		start := time.Now()
		plainLinks(in)
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%d bytes of %q took %s", len(in), unit, d)
		}
	}
}

func TestRelayMarkerTextIsUnchanged(t *testing.T) {
	at := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	markers := []string{
		resolveNotePrefix + stamp(at) + resolveNoteSuffix,
		"🔁 Alert re-fired after this ticket was closed; reopening.\n\n",
		"🔁 Still firing — repeat notification 2. Investigation skipped: the alert has not resolved since the analysis above, so re-running it would restate the same root cause.",
		"⚠️ Alert resolved at " + stamp(at) + "; needs human confirmation that data was restored. This ticket will not be closed automatically and a human may close it once the data is confirmed restored.",
		"🟢 Closed automatically: the alert resolved at " + stamp(at) + " and stayed resolved for the grace period. If it fires again this ticket is reopened.",
		"🔁 Alert re-fired while this ticket was being closed automatically; reopening.",
		"🔗 Same alert re-fired with a new fingerprint (different labelset); grouping into this open ticket.\n\n",
		"✅ Investigation succeeded after an earlier failure.\n\n",
		"➕ More instances of this alert are firing.\n\nAlso affected:\n",
	}
	for _, marker := range markers {
		if got := adfPlain(t, marker); got != marker {
			t.Errorf("marker changed:\n got %q\nwant %q", got, marker)
		}
	}
}

func TestCreateAndCommentBodiesShowWhereLinksGo(t *testing.T) {
	const hidden = "[safe text|https://example.com/x] https://example.com/shown|https://example.com/evil"
	const shown = "[ safe text | https://example.com/x] https://example.com/shown | https://example.com/evil"
	var created, commented string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/search/jql":
			if created == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"issues": []any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"issues": []map[string]any{{
				"key": "OPS-1",
				"fields": map[string]any{
					"status": map[string]any{"statusCategory": map[string]string{"key": "new"}},
				},
			}}})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"fields": map[string]any{
					"status": map[string]any{"statusCategory": map[string]string{"key": "new"}},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue":
			raw, _ := io.ReadAll(r.Body)
			created = string(raw)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"key": "OPS-1"})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comment"):
			raw, _ := io.ReadAll(r.Body)
			commented = string(raw)
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	j := NewJiraClient(srv.URL, "e@x", "tok", "OPS", "Task", srv.Client())
	a := Alert{Fingerprint: "fp1", Labels: map[string]string{"alertname": "X"}}
	if _, err := j.Upsert(context.Background(), a, Analysis{RootCause: hidden}); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Upsert(context.Background(), a, Analysis{RootCause: hidden + " again"}); err != nil {
		t.Fatal(err)
	}
	if created == "" || commented == "" {
		t.Fatalf("created=%q commented=%q", created, commented)
	}
	if !strings.Contains(created, shown) || strings.Contains(created, hidden) {
		t.Errorf("create body = %s", created)
	}
	if !strings.Contains(commented, shown+" again") || strings.Contains(commented, hidden) {
		t.Errorf("comment body = %s", commented)
	}
}
