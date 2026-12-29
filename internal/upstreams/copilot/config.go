package copilot

import (
	"errors"
	"fmt"
	"regexp"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const GitHubDotcomHost = "github.com"

var tenantHost = regexp.MustCompile("^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\\.ghe\\.com$")

func NormalizeGitHubHost(value string) (string, error) {
	h := cases.Lower(language.Und).String(j.Trim(value))
	if h != GitHubDotcomHost && !tenantHost.MatchString(h) {
		return "", errors.New("GitHub host must be github.com or a tenant hostname ending in .ghe.com")
	}
	return h, nil
}

func GitHubWebOrigin(value string) (string, error) {
	h, e := NormalizeGitHubHost(value)
	if e != nil {
		return "", e
	}
	return "https://" + h, nil
}

func GitHubAPIOrigin(value string) (string, error) {
	h, e := NormalizeGitHubHost(value)
	if e != nil {
		return "", e
	}
	return "https://api." + h, nil
}

func obj(v any) *j.Object                         { o, _ := v.(*j.Object); return o }
func child(o *j.Object, k string) *j.Object       { v, _ := o.Object(k); return v }
func array(o *j.Object, k string) *j.Array        { v, _ := o.Array(k); return v }
func text(o *j.Object, k string) string           { v, _ := o.String(k); return v }
func number(o *j.Object, k string) float64        { v, _ := o.Number(k); return v.Float64() }
func with(o *j.Object, k string, v any) *j.Object { c := o.ShallowCopy(); c.Set(k, v); return c }
func without(o *j.Object, k string) *j.Object {
	if !o.Has(k) {
		return o
	}
	c := o.ShallowCopy()
	c.Delete(k)
	return c
}

type ConfigError func(field, expected string) error

func malformedConfig(field, expected string) error {
	return fmt.Errorf("Malformed copilot upstream config: %s must be %s", field, expected)
}

func ParseUpstreamConfig(raw any, fail ConfigError) (*j.Object, error) {
	if fail == nil {
		fail = malformedConfig
	}
	o := obj(raw)
	if o == nil {
		return nil, fail("config", "an object")
	}
	h, ok := o.String("githubHost")
	if !ok {
		return nil, fail("githubHost", "a string")
	}
	h, err := NormalizeGitHubHost(h)
	if err != nil {
		return nil, fail("githubHost", "github.com or a tenant hostname ending in .ghe.com")
	}
	token, ok := o.String("githubToken")
	if !ok {
		return nil, fail("githubToken", "a string")
	}
	token = j.Trim(token)
	if token == "" {
		return nil, fail("githubToken", "a non-empty string")
	}
	user := child(o, "user")
	if user == nil {
		return nil, fail("user", "an object")
	}
	out := j.NewObject()
	for _, k := range []string{"login", "avatar_url"} {
		s, ok := user.String(k)
		if !ok {
			return nil, fail("user."+k, "a string")
		}
		out.Set(k, s)
	}
	if _, ok := user.String("name"); !ok && user.Field("name") != nil {
		return nil, fail("user.name", "a string or null")
	}
	out.Set("name", user.Field("name"))
	if _, ok := j.ReadSafeInteger(user.Field("id")); !ok {
		return nil, fail("user.id", "an integer")
	}
	out.Set("id", user.Field("id"))
	return j.NewObject(j.M("githubHost", h), j.M("githubToken", token), j.M("user", out)), nil
}

func AssertUpstreamRecord(r *s.UpstreamRecord) (*s.UpstreamRecord, error) {
	if r.Kind != "copilot" {
		return nil, fmt.Errorf("Expected copilot upstream record, got %s", r.Kind)
	}
	cfg, err := ParseUpstreamConfig(r.Config, nil)
	if err != nil {
		return nil, err
	}
	out := *r
	out.Config = cfg
	return &out, nil
}

var ParseConfigFromSnapshot = s.NewSnapshotConfigReader("copilot", func(v any) (*j.Object, error) { return ParseUpstreamConfig(v, nil) })
