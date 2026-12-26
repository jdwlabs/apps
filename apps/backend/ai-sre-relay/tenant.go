package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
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
	// tenantLoadTimeout caps what an alert's notice can wait for branding.
	tenantLoadTimeout = 10 * time.Second
)

// tenantBrand identifies the tenant an alert belongs to and its brand color.
type tenantBrand struct {
	Name  string
	Color int // 0xRRGGBB
}

// Hex renders the color the way tenant.yaml and Jira spell it.
func (t tenantBrand) Hex() string { return fmt.Sprintf("#%06x", t.Color) }

// tenantLookup resolves an alert's tenant. ok is false when it has none, or
// when the tenants could not be read; branding never holds up or fails a notice.
type tenantLookup interface {
	TenantOf(ctx context.Context, a Alert) (brand tenantBrand, ok bool)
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
}

func newTenantDirectory(gh *GitHubClient, repo string) *tenantDirectory {
	return &tenantDirectory{gh: gh, repo: repo, now: time.Now}
}

// TenantOf prefers the alert's own tenant label, then the tenant that declares
// the alert's namespace.
func (d *tenantDirectory) TenantOf(ctx context.Context, a Alert) (tenantBrand, bool) {
	name, ns := a.Labels["tenant"], a.Namespace()
	if name == "" && ns == "" {
		return tenantBrand{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.now().Before(d.next) {
		d.reload(ctx)
	}
	if name != "" {
		b, ok := d.byName[name]
		return b, ok
	}
	b, ok := d.byNamespace[ns]
	return b, ok
}

// reload replaces the tenant list, or keeps the previous one when any part of
// it cannot be read. Callers hold mu.
func (d *tenantDirectory) reload(ctx context.Context) {
	lctx, cancel := context.WithTimeout(ctx, tenantLoadTimeout)
	defer cancel()
	byName, byNamespace, err := d.load(lctx)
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
		if err := d.contents(ctx, path, &file); err != nil {
			return nil, nil, err
		}
		raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", path, err)
		}
		var t struct {
			Name       string `yaml:"name"`
			BrandColor string `yaml:"brandColor"`
			Namespaces []struct {
				Name string `yaml:"name"`
			} `yaml:"namespaces"`
		}
		if err := yaml.Unmarshal(raw, &t); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", path, err)
		}
		color, ok := parseHexColor(t.BrandColor)
		if !ok || t.Name == "" {
			slog.Warn("tenant has no usable brand color; its alerts stay unmarked", "file", path, "brandColor", t.BrandColor)
			continue
		}
		b := tenantBrand{Name: t.Name, Color: color}
		byName[t.Name] = b
		for _, ns := range t.Namespaces {
			byNamespace[ns.Name] = b
		}
	}
	return byName, byNamespace, nil
}

// contents decodes the GitHub contents API's answer for a path on the base
// branch.
func (d *tenantDirectory) contents(ctx context.Context, path string, out any) error {
	resp, err := d.gh.req(ctx, http.MethodGet, "/repos/"+d.repo+"/contents/"+path+"?ref="+baseBranch, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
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
