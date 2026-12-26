package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v4"
)

const (
	// tenantRefresh is how long a loaded tenant list is used. Colors and
	// namespaces change rarely, and a stale one only mislabels a notice.
	tenantRefresh = time.Hour
	// tenantRetry is the wait after a failed load, so a GitHub outage costs one
	// attempt per interval instead of one per alert.
	tenantRetry = 10 * time.Minute
	// tenantLoadTimeout caps one load of the tenant list.
	tenantLoadTimeout = 10 * time.Second
)

// tenantName is what may be spliced into a Jira label: Jira refuses the whole
// ticket over a label with a space in it.
var tenantName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// tenantBrand identifies the tenant an alert belongs to and its brand color.
type tenantBrand struct {
	Name  string
	Color int // 0xRRGGBB
}

// Hex renders the color the way tenant.yaml and Jira spell it.
func (t tenantBrand) Hex() string { return fmt.Sprintf("#%06x", t.Color) }

// tenantLookup resolves an alert's tenant. ok is false when it has none, or
// when the tenants are not loaded. It must not block: it is called on the way to
// posting a notice and filing a ticket.
type tenantLookup interface {
	TenantOf(a Alert) (brand tenantBrand, ok bool)
}

// tenantDirectory reads tenants/*/tenant.yaml from the platform repository,
// the one place a tenant's color is declared, so the relay keeps no copy that
// could drift from it.
type tenantDirectory struct {
	gh   *GitHubClient
	repo string
	now  func() time.Time

	mu          sync.Mutex
	byName      map[string]tenantBrand
	byNamespace map[string]tenantBrand
	next        time.Time // when to load again
	loading     bool
	inflight    sync.WaitGroup
}

func newTenantDirectory(gh *GitHubClient, repo string) *tenantDirectory {
	return &tenantDirectory{gh: gh, repo: repo, now: time.Now}
}

// TenantOf prefers the alert's own tenant label, then the tenant that declares
// the alert's namespace. It answers from what is already loaded and leaves a due
// reload running behind it.
func (d *tenantDirectory) TenantOf(a Alert) (tenantBrand, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refreshLocked()
	if name := a.Labels["tenant"]; name != "" {
		b, ok := d.byName[name]
		return b, ok
	}
	b, ok := d.byNamespace[a.Namespace()]
	return b, ok
}

// refresh starts a load if one is due, so the first alert after a start finds
// the tenants already there.
func (d *tenantDirectory) refresh() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refreshLocked()
}

func (d *tenantDirectory) refreshLocked() {
	if d.loading || d.now().Before(d.next) {
		return
	}
	d.loading = true
	d.inflight.Add(1)
	go d.reload()
}

// reload replaces the tenant list, or keeps the previous one when GitHub cannot
// be read.
func (d *tenantDirectory) reload() {
	defer d.inflight.Done()
	ctx, cancel := context.WithTimeout(context.Background(), tenantLoadTimeout)
	defer cancel()
	byName, byNamespace, err := d.load(ctx)

	d.mu.Lock()
	defer d.mu.Unlock()
	d.loading = false
	if err != nil {
		d.next = d.now().Add(tenantRetry)
		slog.Warn("tenant colors unavailable; notices keep the last known ones", "repo", d.repo, "known", len(d.byName), "err", err)
		return
	}
	d.byName, d.byNamespace = byName, byNamespace
	d.next = d.now().Add(tenantRefresh)
}

func (d *tenantDirectory) load(ctx context.Context) (byName, byNamespace map[string]tenantBrand, err error) {
	var entries []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := d.contents(ctx, "tenants", &entries); err != nil {
		return nil, nil, err
	}
	byName, byNamespace = map[string]tenantBrand{}, map[string]tenantBrand{}
	for _, e := range entries {
		if e.Type != "dir" {
			continue
		}
		path := "tenants/" + url.PathEscape(e.Name) + "/tenant.yaml"
		var file struct {
			Content string `json:"content"`
		}
		if err := d.contents(ctx, path, &file); errors.Is(err, errNoContent) {
			continue
		} else if err != nil {
			return nil, nil, err
		}
		raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
		if err != nil {
			slog.Warn("tenant file unreadable; its alerts stay unmarked", "file", path, "err", err)
			continue
		}
		var t struct {
			Name       string `yaml:"name"`
			BrandColor string `yaml:"brandColor"`
			Namespaces []struct {
				Name string `yaml:"name"`
			} `yaml:"namespaces"`
		}
		if err := yaml.Unmarshal(raw, &t); err != nil {
			slog.Warn("tenant file unreadable; its alerts stay unmarked", "file", path, "err", err)
			continue
		}
		color, ok := parseHexColor(t.BrandColor)
		if !ok || !tenantName.MatchString(t.Name) {
			slog.Warn("tenant has no usable name or brand color; its alerts stay unmarked", "file", path, "name", t.Name, "brandColor", t.BrandColor)
			continue
		}
		b := tenantBrand{Name: t.Name, Color: color}
		byName[t.Name] = b
		for _, ns := range t.Namespaces {
			// An unnamed entry would claim every alert that has no namespace.
			if ns.Name != "" {
				byNamespace[ns.Name] = b
			}
		}
	}
	return byName, byNamespace, nil
}

var errNoContent = errors.New("not found")

// contents decodes the GitHub contents API's answer for a path on the base
// branch.
func (d *tenantDirectory) contents(ctx context.Context, path string, out any) error {
	resp, err := d.gh.req(ctx, http.MethodGet, "/repos/"+d.repo+"/contents/"+path+"?ref="+baseBranch, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%s: %w", path, errNoContent)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: status %d", path, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// parseHexColor accepts only the #rrggbb form the tenant schema enforces.
func parseHexColor(s string) (int, bool) {
	hex, found := strings.CutPrefix(s, "#")
	if !found || len(hex) != 6 {
		return 0, false
	}
	n, err := strconv.ParseUint(hex, 16, 32)
	return int(n), err == nil
}
