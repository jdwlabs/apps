package main

import (
	"context"
	"strings"
	"testing"
)

// Steps that got past earlier attempts to tell a harmful one by its words.
var modelSteps = []string{
	"Scale the statefulset back up", "kubectl delete pod web-0", "Tell the owner to boot the server",
	"Open the console and halt the server", "Read the log and recycle the pod", "Check the server and hand it a restart",
	"No action: boot it", "Check the log, restarting it helps", "Check the disk and rm -rf the old logs", "Check who stopped it",
}

func TestTheModelsStepNeverReachesAPost(t *testing.T) {
	for _, step := range modelSteps {
		short := goodShort()
		short.NextStep = step
		for name, p := range map[string]Post{"firing": {Short: short}, "ended": {Short: short, Ended: true}, "lost": {Short: short, Lost: true}} {
			if got := p.text(postAlert(), testLink, nil); strings.Contains(got, step) {
				t.Errorf("%s: %q posted:\n%s", name, step, got)
			}
		}
	}
}

func TestTheNextStepIsTheRulesActionAsItStands(t *testing.T) {
	for _, action := range []string{
		"Read the server log first. Do not delete the pod or restart it.", "Change nothing yet: list which virtual machines still run.",
		"Check whether ArgoCD has synced the app.", "Open the app in ArgoCD and see what is unhealthy.", "Restart the pod.",
		"Nothing yet. If it is not back by 01:50, open the runbook, step 1.",
	} {
		a := postAlert()
		a.Annotations["action"] = action
		for name, p := range map[string]Post{"short": {Short: goodShort()}, "no answer": {}} {
			if got := p.text(a, testLink, nil); !strings.Contains(got, "\nNext: "+action+"\n") {
				t.Errorf("%s: %q:\n%s", name, action, got)
			}
		}
	}
}

func TestWithoutAnActionTheStepIsTheRelays(t *testing.T) {
	down := postAlert()
	down.Annotations = map[string]string{"summary": "The shop is not running"}
	for name, tc := range map[string]struct {
		a    Alert
		link string
		post Post
		want string
	}{
		"running":          {postAlert(), testLink, Post{Short: goodShort()}, leaveIt + suggested},
		"off":              {down, testLink, Post{Short: goodShort()}, checkWork + andSuggest},
		"no ticket":        {postAlert(), noTicket, Post{Short: goodShort()}, askAgent},
		"off, ticket full": {down, testLink, Post{Short: goodShort(), Unsaved: true}, checkWork + orAskAgent},
		"ticket full":      {postAlert(), testLink, Post{Short: goodShort(), Unsaved: true}, askAgent},
		"failed, unsaved":  {postAlert(), testLink, Post{Unsaved: true}, askAgent},
		"no usable answer": {down, testLink, Post{}, noAnswer},
		"lost data":        {down, testLink, Post{Short: goodShort(), Lost: true}, "Next: check that the data is restored."},
		"ended":            {down, testLink, Post{Short: goodShort(), Ended: true}, "Nothing to do, the alert has ended."},
	} {
		if got := tc.post.text(tc.a, tc.link, nil); !strings.Contains(got, "\n"+tc.want+"\n") {
			t.Errorf("%s: want %q:\n%s", name, tc.want, got)
		}
	}
}

func TestAPostNeverPointsAtATicketThatLacksTheReport(t *testing.T) {
	short := goodShort()
	short.Cause = "It hung, restart it."
	for _, got := range []string{
		Post{Short: short}.text(postAlert(), noTicket, nil),
		Post{Short: short, Unsaved: true}.text(postAlert(), testLink, nil),
	} {
		if strings.Contains(got, "on the ticket") || strings.Contains(got, "see the ticket") {
			t.Errorf("got:\n%s", got)
		}
	}
	if got := (Post{Short: goodShort(), Unsaved: true}).text(postAlert(), testLink, nil); !strings.HasSuffix(got, testLink+fullTicket) {
		t.Errorf("got:\n%s", got)
	}
}

func TestAFieldThatAdvisesIsRefused(t *testing.T) {
	for _, text := range []string{
		"The pod is stuck, delete it.", "The fix is to restart the server.", "Restarting the server will fix it.",
		"Kindly restart the server.", "The server is hung - restart it.", "Full logs, so delete the pod", "Boot the server.",
		"It hangs; halt it and recycle the pod", "You should restart it", "Run kubectl -n games delete pod web-0", "Then rm -rf /var/log",
	} {
		short := goodShort()
		short.Problem, short.Affected, short.Cause, short.Evidence, short.Unknown = text, text, text, text, text
		got := Post{Short: short}.text(postAlert(), testLink, nil)
		if strings.Contains(got, strings.TrimRight(text, ".")) || !strings.Contains(got, "\n"+causeOnTicket+"\n") {
			t.Errorf("%q:\n%s", text, got)
		}
	}
}

func TestAStatementOfFactPasses(t *testing.T) {
	for _, fact := range []string{
		"The server was restarted at 21:55.", "The statefulset is scaled to 0 replicas.", "The pod was deleted.",
		"The job stopped and was not started again.", "ArgoCD has synced the app.", "Do not know why it restarts.",
	} {
		short := goodShort()
		short.Cause = fact
		if got := (Post{Short: short}).text(postAlert(), testLink, nil); !strings.Contains(got, "Probable cause (AI): "+fact) {
			t.Errorf("%q refused:\n%s", fact, got)
		}
	}
}

func TestTheSuggestionIsOnTheTicketAndMarkedUnchecked(t *testing.T) {
	short := goodShort()
	short.NextStep = "Scale the statefulset back up"
	got := short.ticketText()
	if !strings.HasSuffix(got, "\n\n## The AI's suggestion (not checked)\n\nScale the statefulset back up") || strings.Contains(got, "Next step") {
		t.Fatalf("got:\n%s", got)
	}
}

// The shape of a real answer that told the reader to start a server which had
// been stopped for planned work.
const stoppedServerReply = "<summary>\n" +
	`{"problem":"Players cannot join the game server","affected":"Everyone who plays on it",` +
	`"cause":"The statefulset games-server is scaled to 0 replicas, so the server pod is not running.",` +
	`"confidence":"high","evidence":"the statefulset and its events","unknown":"who or what scaled it to 0",` +
	`"next_step":"Scale the statefulset back up: kubectl scale statefulset games-server --replicas=1 -n games"}` +
	"\n</summary>\n\n## Root Cause\n\n**The statefulset `games-server` is scaled to 0 replicas.**\n"

func TestTheAnswerThatSaidToStartAStoppedServerAsksForPlannedWork(t *testing.T) {
	short, _ := splitShort(stoppedServerReply)
	d, posts := postHook(t)
	p := NewPipeline(fakeHolmes{an: Analysis{RootCause: "x", Short: short}}, fakePatcher{}, &fakeJira{key: "OPS-1"}, &fakeGH{}, d, silentLogger())
	_ = p.Handle(context.Background(), Alert{Fingerprint: "f", Status: statusFiring,
		Labels: map[string]string{"alertname": "GameServerUnreachable", "severity": "critical", "namespace": "games"}})
	got := posts()[0]
	if strings.Contains(got, "kubectl") || !strings.Contains(got, "\n"+checkWork+andSuggest+"\n") {
		t.Fatalf("got:\n%s", got)
	}
}
