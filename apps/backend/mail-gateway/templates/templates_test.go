package templates

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const host = "app.example.test"

func newRenderer(t *testing.T) *Renderer {
	t.Helper()
	renderer, err := New([]string{host, "localhost:4200"})
	if err != nil {
		t.Fatal(err)
	}
	return renderer
}

func TestGolden(t *testing.T) {
	renderer := newRenderer(t)
	for _, id := range []string{VerifyEmail, ResetPassword} {
		t.Run(id, func(t *testing.T) {
			rendered, err := renderer.Render(id, "en", Data{
				Link: "https://" + host + "/" + id + "?token=abc123&lang=en", ExpiresInMinutes: 30,
			})
			if err != nil {
				t.Fatal(err)
			}
			for name, got := range map[string]string{
				"subject.txt": rendered.Subject + "\n", "body.html": rendered.HTML, "body.txt": rendered.Text,
			} {
				golden := filepath.Join("testdata", id+".en."+name)
				if *update {
					if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatal(err)
				}
				if got != string(want) {
					t.Errorf("%s differs from %s:\n%s", name, golden, got)
				}
			}
		})
	}
}

func TestHostileValueIsEscapedInHTML(t *testing.T) {
	rendered, err := newRenderer(t).Render(VerifyEmail, "en", Data{
		Link: "https://" + host + `/verify?t="><script>alert('x')</script>`, ExpiresInMinutes: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"<script>", `"><`, "alert('x')</"} {
		if strings.Contains(rendered.HTML, raw) {
			t.Errorf("the HTML part carries %q unescaped:\n%s", raw, rendered.HTML)
		}
	}
}

func TestLinkAllowList(t *testing.T) {
	renderer := newRenderer(t)
	for _, link := range []string{
		"https://app.example.test/v?t=1",
		"https://APP.example.test/v",
		"http://localhost:4200/v",
	} {
		if _, err := renderer.Render(VerifyEmail, "en", Data{Link: link, ExpiresInMinutes: 30}); err != nil {
			t.Errorf("%q refused: %v", link, err)
		}
	}
	for _, link := range []string{
		"",
		"/relative",
		"http://app.example.test/v",
		"javascript:alert(1)",
		"https://evil.test/v",
		"https://app.example.test.evil.test/v",
		"https://app.example.test:8443/v",
		"https://app.example.test@evil.test/v",
		"https://user@app.example.test/v",
		`https://evil.test\@app.example.test/v`,
		"https://app.example.test/v\r\nBcc: x@evil.test",
		"https://app.example.test/v see https://evil.test",
		"//app.example.test/v",
	} {
		_, err := renderer.Render(VerifyEmail, "en", Data{Link: link, ExpiresInMinutes: 30})
		if !errors.Is(err, ErrLink) {
			t.Errorf("%q: got %v, want ErrLink", link, err)
		}
	}
}

func TestRenderRefusals(t *testing.T) {
	renderer := newRenderer(t)
	good := Data{Link: "https://" + host + "/v", ExpiresInMinutes: 30}
	for name, call := range map[string]struct {
		id, locale string
		data       Data
		want       error
	}{
		"unknown template": {"nope", "en", good, ErrUnknownTemplate},
		"unknown locale":   {VerifyEmail, "xx", good, ErrUnknownTemplate},
		"no expiry":        {VerifyEmail, "en", Data{Link: good.Link}, ErrExpiry},
	} {
		if _, err := renderer.Render(call.id, call.locale, call.data); !errors.Is(err, call.want) {
			t.Errorf("%s: got %v, want %v", name, err, call.want)
		}
	}
	if _, err := New(nil); err == nil {
		t.Error("a renderer without an allow-list was built")
	}
}

func TestAged(t *testing.T) {
	for name, test := range map[string]struct {
		minutes int
		age     time.Duration
		want    int
		err     error
	}{
		"fresh":                 {30, 0, 30, nil},
		"seconds old":           {30, 5 * time.Second, 30, nil},
		"waited":                {30, 20 * time.Minute, 10, nil},
		"made by a fast clock":  {30, -time.Minute, 30, nil},
		"shortest link, polled": {1, 5 * time.Second, 1, nil},
		"about to expire":       {30, 29*time.Minute + 45*time.Second, 0, ErrExpired},
		"expired":               {30, 30 * time.Minute, 0, ErrExpired},
		"out of range":          {maxExpiryMinutes + 1, 0, 0, ErrExpiry},
		"no expiry":             {0, 0, 0, ErrExpiry},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Data{ExpiresInMinutes: test.minutes}.Aged(test.age)
			if !errors.Is(err, test.err) || (err == nil && got.ExpiresInMinutes != test.want) {
				t.Errorf("got %d minutes and %v, want %d and %v", got.ExpiresInMinutes, err, test.want, test.err)
			}
		})
	}
}
