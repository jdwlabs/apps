package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type stubTenants map[string]tenantBrand

func (s stubTenants) TenantOf(a Alert) (tenantBrand, bool) {
	b, ok := s[a.Labels["tenant"]]
	return b, ok
}

var redTenant = stubTenants{"jdwillmsen": {Name: "jdwillmsen", Color: 0xDC2626}}

// tenantRepo serves the contents API for a set of tenant.yaml files and counts
// the listings, which happen once per load.
type tenantRepo struct {
	files   map[string]string
	missing string // a tenant directory with no tenant.yaml
	lists   atomic.Int64
	down    atomic.Bool
}

func (r *tenantRepo) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	const root = "/repos/o/platform/contents/tenants"
	if req.URL.Path == root {
		r.lists.Add(1)
	}
	if r.down.Load() || req.URL.Query().Get("ref") != baseBranch {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if req.URL.Path == root {
		list := []map[string]string{{"name": "README.md", "type": "file"}}
		for name := range r.files {
			list = append(list, map[string]string{"name": name, "type": "dir"})
		}
		_ = json.NewEncoder(w).Encode(list)
		return
	}
	name := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, root+"/"), "/tenant.yaml")
	body, ok := r.files[name]
	if !ok || name == r.missing {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(body))})
}

func newTestDirectory(t *testing.T, r *tenantRepo) (*tenantDirectory, *time.Time) {
	t.Helper()
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	clock := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	d := newTenantDirectory(NewGitHubClient(srv.URL, StaticGitHubToken("t"), nil, nil, nil, srv.Client()), "o/platform")
	d.now = func() time.Time { return clock }
	return d, &clock
}

// loaded runs any due load to completion, then answers from it.
func loaded(d *tenantDirectory, a Alert) (tenantBrand, bool) {
	d.refresh()
	d.inflight.Wait()
	return d.TenantOf(a)
}

func labelled(kv ...string) Alert {
	a := Alert{Labels: map[string]string{"alertname": "X"}}
	for i := 0; i < len(kv); i += 2 {
		a.Labels[kv[i]] = kv[i+1]
	}
	return a
}

func TestTenantOf(t *testing.T) {
	d, _ := newTestDirectory(t, &tenantRepo{files: map[string]string{
		"jdwillmsen": "name: jdwillmsen\nbrandColor: \"#dc2626\"\nnamespaces:\n  - name: jdwillmsen-prd\n",
		"platform":   "name: platform\nbrandColor: \"#06b6d4\"\nnamespaces:\n  - name: argocd\n  - name: database\n",
		"nocolor":    "name: nocolor\nnamespaces:\n  - name: nocolor-prd\n",
	}})
	cases := []struct {
		name string
		a    Alert
		want string
	}{
		{"by tenant label", labelled("tenant", "jdwillmsen"), "jdwillmsen"},
		{"by namespace", labelled("namespace", "database"), "platform"},
		{"label wins over namespace", labelled("tenant", "jdwillmsen", "namespace", "database"), "jdwillmsen"},
		{"unknown label is not guessed from the namespace", labelled("tenant", "gone", "namespace", "database"), ""},
		{"unknown namespace", labelled("namespace", "default"), ""},
		{"tenant without a color", labelled("namespace", "nocolor-prd"), ""},
		{"neither", labelled(), ""},
	}
	for _, tc := range cases {
		b, ok := loaded(d, tc.a)
		if b.Name != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: got %q ok=%v, want %q", tc.name, b.Name, ok, tc.want)
		}
	}
	if b, _ := loaded(d, labelled("tenant", "jdwillmsen")); b.Hex() != "#dc2626" {
		t.Errorf("color = %s", b.Hex())
	}
}

func TestTenantDirectoryRefreshesAndKeepsLastKnown(t *testing.T) {
	r := &tenantRepo{files: map[string]string{"a": "name: a\nbrandColor: \"#000001\"\n"}}
	d, clock := newTestDirectory(t, r)
	color := func() int {
		b, _ := loaded(d, labelled("tenant", "a"))
		return b.Color
	}

	r.down.Store(true)
	if color() != 0 || color() != 0 {
		t.Fatal("a tenant was known before any load succeeded")
	}
	if n := r.lists.Load(); n != 1 {
		t.Fatalf("%d loads during an outage, want 1 per retry interval", n)
	}

	r.down.Store(false)
	*clock = clock.Add(tenantRetry)
	if color() != 1 || color() != 1 {
		t.Fatal("not loaded after the retry interval")
	}
	if n := r.lists.Load(); n != 2 {
		t.Fatalf("%d loads, want the list reused until the refresh is due", n)
	}

	r.files["a"] = "name: a\nbrandColor: \"#000002\"\n"
	*clock = clock.Add(tenantRefresh)
	if color() != 2 {
		t.Fatal("a changed color was not picked up")
	}

	r.down.Store(true)
	*clock = clock.Add(tenantRefresh)
	if color() != 2 {
		t.Fatal("a failed refresh dropped the last known color")
	}
}

func TestTenantOfNeverWaitsForALoad(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	d := newTenantDirectory(NewGitHubClient(srv.URL, StaticGitHubToken("t"), nil, nil, nil, srv.Client()), "o/platform")

	answered := make(chan bool)
	go func() {
		_, first := d.TenantOf(labelled("tenant", "a"))
		_, second := d.TenantOf(labelled("tenant", "a"))
		answered <- first || second
	}()
	select {
	case ok := <-answered:
		if ok {
			t.Error("a tenant was known before any load finished")
		}
	case <-time.After(5 * time.Second):
		t.Error("TenantOf waited for the load")
	}
	close(release)
	d.inflight.Wait()
}

func TestTenantDirectorySkipsBadEntries(t *testing.T) {
	d, _ := newTestDirectory(t, &tenantRepo{
		files: map[string]string{
			"good":    "name: good\nbrandColor: \"#000001\"\n",
			"broken":  "name: [\n",
			"spaced":  "name: two words\nbrandColor: \"#000002\"\nnamespaces:\n  - name: spaced-prd\n",
			"nofile":  "",
			"unnamed": "name: unnamed\nbrandColor: \"#000003\"\nnamespaces:\n  - name: \"\"\n",
		},
		missing: "nofile",
	})
	if b, ok := loaded(d, labelled("tenant", "good")); !ok || b.Color != 1 {
		t.Errorf("good tenant lost to its neighbours: %+v ok=%v", b, ok)
	}
	if b, ok := loaded(d, labelled("namespace", "spaced-prd")); ok {
		t.Errorf("a name Jira would refuse as a label was accepted: %q", b.Name)
	}
	if b, ok := loaded(d, labelled()); ok {
		t.Errorf("an alert with no namespace was given to %q", b.Name)
	}
}

func TestParseHexColor(t *testing.T) {
	for in, want := range map[string]int{"#06b6d4": 0x06B6D4, "#F97316": 0xF97316} {
		if got, ok := parseHexColor(in); !ok || got != want {
			t.Errorf("%q = %#x, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "06b6d4", "#06b", "#06b6d4ff", "#+6b6d4", "#gggggg", "red"} {
		if _, ok := parseHexColor(in); ok {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestDiscordNotifyTagsTenant(t *testing.T) {
	var body struct {
		Embeds []discordEmbed `json:"embeds"`
	}
	srv := newRecordingServer(t, &body)
	defer srv.Close()
	d := NewDiscordNotifier(srv.URL, "https://j.example", srv.Client(), withDiscordTenants(redTenant))

	a := labelled("tenant", "jdwillmsen", "severity", "warning")
	if err := d.Notify(context.Background(), a, Analysis{RootCause: "x"}, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(body.Embeds) != 2 {
		t.Fatalf("got %d embeds, want the alert and the tenant tag", len(body.Embeds))
	}
	if body.Embeds[0].Color != colorOrange {
		t.Errorf("alert color = %#x, want its severity color kept", body.Embeds[0].Color)
	}
	if tag := body.Embeds[1]; tag.Color != 0xDC2626 || tag.Description != "Tenant: **jdwillmsen**" {
		t.Errorf("tag = %+v", tag)
	}

	if err := d.Notify(context.Background(), labelled(), Analysis{RootCause: "x"}, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(body.Embeds) != 1 {
		t.Errorf("got %d embeds for an alert with no tenant, want 1", len(body.Embeds))
	}
}

func TestTenantTagCountsTowardDiscordTotal(t *testing.T) {
	d := NewDiscordNotifier("http://x", "https://j.example", nil, withDiscordTenants(redTenant))
	pr := PRLink(strings.Repeat("9", 1500))
	patch := &Patch{Rationale: strings.Repeat("r", 2000)}
	a := labelled("tenant", "jdwillmsen", "namespace", strings.Repeat("n", 2000), "severity", "critical")
	total := 0
	for _, e := range d.buildEmbeds(a, Analysis{RootCause: strings.Repeat("long line\n", 900)}, "OPS-7", &pr, patch) {
		total += embedChars(e)
	}
	if total > maxEmbedTotal {
		t.Errorf("message = %d chars, over %d", total, maxEmbedTotal)
	}
}

func TestJiraCreateMarksTenant(t *testing.T) {
	var created struct {
		Fields struct {
			Labels      []string        `json:"labels"`
			Description json.RawMessage `json:"description"`
		} `json:"fields"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &created); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"key":"OPS-1"}`))
	}))
	defer srv.Close()
	j := NewJiraClient(srv.URL, "e", "t", "OPS", "Task", srv.Client(), withJiraTenants(redTenant))

	if _, err := j.create(context.Background(), labelled("tenant", "jdwillmsen"), Analysis{RootCause: "cause"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(created.Fields.Labels, "tenant-jdwillmsen") {
		t.Errorf("labels = %v", created.Fields.Labels)
	}
	desc := string(created.Fields.Description)
	if !strings.Contains(desc, `"color":"#dc2626"`) || !strings.Contains(desc, "Tenant: jdwillmsen") || !strings.Contains(desc, "cause") {
		t.Errorf("description = %s", desc)
	}

	if _, err := j.create(context.Background(), labelled(), Analysis{RootCause: "cause"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(created.Fields.Description), "Tenant:") || len(created.Fields.Labels) != 3 {
		t.Errorf("untenanted ticket marked: %v %s", created.Fields.Labels, created.Fields.Description)
	}
}
