package cpplugins_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/plugins"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{"constants": func(c *testvec.Case) { c.Check(cpplugins.PluginsAPIBasePath, nil) }}
	for _, file := range []string{"sdk", "webRuntime", "webAsset", "manage", "readFailures"} {
		handlers[file] = func(c *testvec.Case) {
			s := cptest.New(c)
			fixtures, _ := c.Raw.Object("plugins")
			// httptest requires valid escapes. Preserve the original pathname for
			// malformed requests so the asset parser sees the bytes on the wire.
			steps, _ := c.Raw.Array("steps")
			index := 0
			s.Mux.Setup = func(_ http.ResponseWriter, r *http.Request) (bool, error) {
				target, _ := steps.At(index).(*j.Object).String("path")
				index++
				path, _, _ := strings.Cut(target, "?")
				if _, err := url.PathUnescape(path); err != nil {
					r.URL.RawPath = path
				}
				return false, nil
			}
			cpplugins.Register(s.Mux, cpplugins.Deps{Repo: s.Repo, Resolvers: s.Resolvers, PluginManager: manager{c, s, fixtures}})
			s.Run(c)
		}
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers}, handlers)
}

type manager struct {
	c        *testvec.Case
	s        *cptest.Scenario
	fixtures *j.Object
}

func (m manager) call(name string, args ...any) (any, error) {
	m.s.Trace(append([]any{name}, args...)...)
	raw, ok := m.fixtures.Get(name)
	if !ok {
		m.c.Fatalf("unexpected plugin call %s", name)
	}
	o, _ := raw.(*j.Object)
	if msg, ok := o.String("error"); ok {
		return nil, errors.New(msg)
	}
	if op, ok := o.Object("operationError"); ok {
		code, _ := op.String("code")
		msg, _ := op.String("message")
		inUse, _ := op.Array("inUse")
		diagnostics, _ := op.Array("diagnostics")
		return nil, plugins.NewPluginOperationError(code, msg, inUse, diagnostics)
	}
	return m.c.Decode(raw), nil
}

func (m manager) object(name string, args ...any) (*j.Object, error) {
	v, err := m.call(name, args...)
	o, _ := v.(*j.Object)
	return o, err
}
func (m manager) GetWebRuntimeResponse(_ context.Context, _ plugins.Repository, url func(string, string, string) string) (*j.Object, error) {
	o, err := m.object("getWebRuntimeResponse")
	if err != nil {
		return nil, err
	}
	list, _ := o.Array("plugins")
	for _, item := range list.All() {
		p := item.(*j.Object)
		p.Set("entryUrl", url(p.Field("id").(string), p.Field("sha256").(string), p.Field("entry").(string)))
	}
	return o, nil
}
func (m manager) ReadWebAsset(_ context.Context, id, sha, path string, _ plugins.Repository, _ plugins.FileStore) ([]byte, error) {
	v, err := m.call("readWebAsset", id, sha, path)
	data, _ := v.([]byte)
	return data, err
}
func (m manager) ListReports(context.Context, plugins.Repository) (*j.Array, error) {
	v, err := m.call("listReports")
	list, _ := v.(*j.Array)
	return list, err
}
func (m manager) ReadArchive(_ context.Context, id string, _ plugins.Repository, _ plugins.FileStore) (*plugins.ArchiveDownload, error) {
	o, err := m.object("readArchive", id)
	if err != nil || o == nil {
		return nil, err
	}
	return &plugins.ArchiveDownload{Bytes: o.Field("bytes").([]byte), Filename: o.Field("filename").(string)}, nil
}
func (m manager) ValidateArchive(_ context.Context, data []byte, _ plugins.Repository) (*j.Object, error) {
	return m.object("validateArchive", data)
}
func (m manager) InstallOrUpdate(_ context.Context, data []byte, _ plugins.Repository, _ plugins.FileStore) (*j.Object, error) {
	return m.object("installOrUpdate", data)
}
func (m manager) SetEnabled(_ context.Context, id string, enabled bool, _ plugins.Repository, _ plugins.FileStore) (*j.Object, error) {
	return m.object("setEnabled", id, enabled)
}
func (m manager) Uninstall(_ context.Context, id string, _ plugins.Repository, _ plugins.FileStore) error {
	_, err := m.call("uninstall", id)
	return err
}

func (m manager) GetEnabledManifest(_ context.Context, id string, _ plugins.Repository) (*j.Object, error) {
	return m.object("getEnabledManifest", id)
}

func (m manager) WithPluginLease(_ context.Context, requirements plugins.Requirements, _ func() (plugins.Repository, plugins.FileStore), work func() (any, error)) (any, error) {
	m.s.Trace("withPluginLease", requirements)
	return work()
}
