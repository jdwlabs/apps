// Package templates renders a template id, locale and data into a subject, an
// HTML body and a plain-text body. It depends on nothing else in the service.
package templates

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io/fs"
	"net/url"
	"path"
	"slices"
	"strings"
	texttemplate "text/template"
	"time"
	"unicode"
)

const (
	VerifyEmail   = "verify-email"
	ResetPassword = "reset-password"

	maxExpiryMinutes = 7 * 24 * 60
	// A link with less time left than this would be dead before it is opened.
	minLinkLife = 30 * time.Second
)

//go:embed files
var files embed.FS

// Data is every variable a template may use.
type Data struct {
	Link             string `json:"link"`
	ExpiresInMinutes int    `json:"expiresInMinutes"`
}

// Aged returns the data as it stands once age has passed since the link was
// made, so a mail that waited states the time really left. It returns
// ErrExpired when the link is no longer worth sending.
func (d Data) Aged(age time.Duration) (Data, error) {
	if d.ExpiresInMinutes < 1 || d.ExpiresInMinutes > maxExpiryMinutes {
		return d, ErrExpiry
	}
	left := time.Duration(d.ExpiresInMinutes)*time.Minute - max(age, 0)
	if left < minLinkLife {
		return d, ErrExpired
	}
	d.ExpiresInMinutes = int((left + time.Minute - 1) / time.Minute)
	return d, nil
}

type Rendered struct {
	Subject string
	HTML    string
	Text    string
}

var (
	ErrUnknownTemplate = errors.New("no such template and locale")
	ErrLink            = errors.New("the link is not an https url on an allowed host")
	ErrExpiry          = errors.New("the expiry is out of range")
	ErrExpired         = errors.New("the link expired before the message could be sent")
)

type definition struct {
	subject *texttemplate.Template
	html    *htmltemplate.Template
	text    *texttemplate.Template
}

type Renderer struct {
	definitions map[string]definition
	// hosts holds "host" or "host:port" exactly as it must appear in a link.
	hosts []string
}

// New loads every template. Links may only point at one of allowedHosts, which
// come from configuration and never from a request.
func New(allowedHosts []string) (*Renderer, error) {
	if len(allowedHosts) == 0 {
		return nil, errors.New("no allowed link hosts")
	}
	renderer := &Renderer{definitions: map[string]definition{}}
	for _, host := range allowedHosts {
		renderer.hosts = append(renderer.hosts, strings.ToLower(host))
	}

	paths, err := fs.Glob(files, "files/*/*")
	if err != nil {
		return nil, err
	}
	for _, dir := range paths {
		key := path.Base(path.Dir(dir)) + "/" + path.Base(dir)
		subject, err := texttemplate.ParseFS(files, dir+"/subject.txt")
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		html, err := htmltemplate.ParseFS(files, dir+"/body.html")
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		text, err := texttemplate.ParseFS(files, dir+"/body.txt")
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		renderer.definitions[key] = definition{subject, html, text}
	}
	return renderer, nil
}

// NewPreview renders for local review, allowing the host of the link given.
func NewPreview(link string) (*Renderer, error) {
	parsed, err := url.Parse(link)
	if err != nil || parsed.Host == "" {
		return nil, ErrLink
	}
	return New([]string{parsed.Host})
}

func (r *Renderer) Render(id, locale string, data Data) (Rendered, error) {
	found, ok := r.definitions[id+"/"+locale]
	if !ok {
		return Rendered{}, ErrUnknownTemplate
	}
	link, err := r.link(data.Link)
	if err != nil {
		return Rendered{}, err
	}
	if data.ExpiresInMinutes < 1 || data.ExpiresInMinutes > maxExpiryMinutes {
		return Rendered{}, ErrExpiry
	}
	data.Link = link

	var subject, html, text bytes.Buffer
	if err := found.subject.Execute(&subject, data); err != nil {
		return Rendered{}, err
	}
	if err := found.html.Execute(&html, data); err != nil {
		return Rendered{}, err
	}
	if err := found.text.Execute(&text, data); err != nil {
		return Rendered{}, err
	}
	return Rendered{Subject: strings.TrimSpace(subject.String()), HTML: html.String(), Text: text.String()}, nil
}

// link returns the normalised url. Errors never include the value, which
// carries a single-use token.
func (r *Renderer) link(value string) (string, error) {
	// Browsers read a backslash as a slash and drop some control characters,
	// so either can make the host they visit differ from the host checked here.
	if strings.ContainsFunc(value, func(c rune) bool { return c == '\\' || unicode.IsSpace(c) || unicode.IsControl(c) }) {
		return "", ErrLink
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.User != nil || !slices.Contains(r.hosts, strings.ToLower(parsed.Host)) {
		return "", ErrLink
	}
	local := parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1"
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || !local) {
		return "", ErrLink
	}
	return parsed.String(), nil
}
