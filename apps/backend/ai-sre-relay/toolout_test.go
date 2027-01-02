package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStripToolOutput(t *testing.T) {
	in := "Rate rose.\n- << {\"type\": \"promql\", \"tool_name\": \"execute_prometheus_range_query\", \"tool_call_id\": \"call-1\"} >>\n" +
		"- Then << {\"type\": \"promql\", \"tool_name\": \"q\"} >> it fell.\n" +
		"<tool_response>\nraw rows\n</tool_response>\n<< {\"type\": \"promql\", \"tool_na\nKeep cat <<EOF."
	want := "Rate rose.\n- Then  it fell.\nKeep cat <<EOF."
	if got := stripToolOutput(in); got != want {
		t.Fatalf("got %q", got)
	}
}

func TestMoreToolMarkupIsRemoved(t *testing.T) {
	for name, in := range map[string]string{
		"multi-line placeholder": "<< {\"type\": \"promql\",\n \"tool_name\": \"q\"} >>",
		"closer inside":          `<< {"type": "promql", "query": "a >> b"} >>`,
		"tool_output":            "<tool_output>\nraw rows\n</tool_output>",
		"special tokens":         "<|tool_call|>\nraw rows\n<|/tool_call|>",
		"bracket form":           `[TOOL_CALLS] [{"name": "q"}]`,
		"invoke":                 "<invoke name=\"q\">\nraw rows\n</invoke>",
	} {
		if got := strings.TrimSpace(stripToolOutput("Before.\n" + in + "\nAfter.")); strings.Join(strings.Fields(got), " ") != "Before. After." {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestShortFieldsCarryNoToolMarkup(t *testing.T) {
	short, _ := splitShort(`<summary>{"problem":"Down <tool_call>x</tool_call>","cause":"full << {\"type\": \"promql\"} >>"}</summary>`)
	if short.Problem != "Down" || short.Cause != "full" {
		t.Fatalf("got %+v", short)
	}
}

func TestAReportThatIsOnlyAToolCallIsAskedAgain(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]string{"analysis": "<summary>{\"problem\":\"p\"}</summary>\n<tool_call>x</tool_call>"})
	}))
	defer srv.Close()
	_, err := NewHolmesClient(srv.URL, "m", srv.Client()).Investigate(context.Background(), postAlert())
	if err == nil || calls != investigateAttempts {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestAMentionedTagLosesNoText(t *testing.T) {
	for _, in := range []string{
		"The log shows the token <|tool_call|> once.\n\nRaise the limit.",
		"It printed <tool_output> in the log.\n\nRaise the limit.",
		`The API has <invoke name="GetOrder"> in it.` + "\n\nRaise the limit.",
		"The parser saw [TOOL_CALL] in a log line and failed.\nRaise the limit.",
		"<tool_output> is what the proxy calls it.\nRaise the limit.",
		"The token <tool_output> appears.\n\n<tool_output>\nraw rows\n</tool_output>\n\nRaise the limit.",
	} {
		got := stripToolOutput(in)
		if !strings.Contains(got, "Raise the limit.") || strings.Contains(got, "raw rows") {
			t.Errorf("%q became %q", in, got)
		}
		if first := strings.SplitN(in, "\n", 2)[0]; !strings.HasPrefix(got, first) {
			t.Errorf("first line lost: %q", got)
		}
	}
	for _, call := range []string{"<tool_output>\n{\"rows\": 1}", "<invoke name=\"q\">\n<parameter name=\"x\">up", "<|tool_call|>\n[{\"name\": \"q\"}"} {
		if got := strings.TrimSpace(stripToolOutput("Before.\n" + call)); got != "Before." {
			t.Errorf("unfinished call kept: %q", got)
		}
	}
}
