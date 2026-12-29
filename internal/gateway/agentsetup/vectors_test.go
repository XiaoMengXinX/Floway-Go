package agentsetup

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func str(o *jsonx.Object, key string) string        { v, _ := o.String(key); return v }
func obj(o *jsonx.Object, key string) *jsonx.Object { v, _ := o.Object(key); return v }
func arr(o *jsonx.Object, key string) *jsonx.Array  { v, _ := o.Array(key); return v }
func number(o *jsonx.Object, key string) int64      { v, _ := jsonx.ReadSafeInteger(o.Field(key)); return v }
func stringsOf(a *jsonx.Array) []string {
	var out []string
	for _, v := range a.All() {
		out = append(out, v.(string))
	}
	return out
}
func digest(text string) *jsonx.Object {
	return object("utf16Length", jsonx.UTF16Len(text), "byteLength", len(text), "sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(text))))
}

func TestVectors(t *testing.T) {
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"agentSetupCreateBody":    zodtest.SafeParse(AgentSetupCreateBody),
		"agentSetupHeartbeatBody": zodtest.SafeParse(AgentSetupHeartbeatBody),
		"agentSetupUpdateBody":    zodtest.SafeParse(AgentSetupUpdateBody),
		"AGENT_SETUP_TOKEN_PREFIX_PATTERN": func(c *testvec.Case) {
			c.Check(AgentSetupTokenPrefixPattern.MatchString(testvec.Arg[string](c, 0)), nil)
		},
		"generateAgentSetupToken": func(c *testvec.Case) {
			c.Check(GenerateAgentSetupToken(bytes.NewReader(testvec.Field[[]byte](c, "random"))))
		},
		"renderShellPrefix": renderVector, "renderPowerShellPrefix": renderVector,
		"diagnostics": diagnosticsVector, "generateAssets": generateVector, "scriptAssets": assetVector,
		"routes": routesVector,
	})
}

func assetVector(c *testvec.Case) {
	symbol := str(c.Raw, "symbol")
	var text string
	switch symbol {
	case "SETUP_SCRIPT_SOURCE_FRAGMENTS":
		out := jsonx.NewArray()
		for _, f := range SetupScriptSourceFragments {
			out.Append(jsonx.NewArray(f.File, f.Name))
		}
		c.Check(out, nil)
		return
	case "SETUP_SCRIPT_BODIES":
		text = SetupScriptBodies[testvec.Arg[string](c, 0)][testvec.Arg[string](c, 1)]
	case "SETUP_BASH_COMMON":
		text = SetupBashCommon
	case "SETUP_POWERSHELL_COMMON":
		text = SetupPowerShellCommon
	default:
		var ok bool
		text, ok = sourceByName[symbol]
		if !ok {
			c.Fatal(symbol)
		}
	}
	c.Check(digest(text), nil)
}

func renderVector(c *testvec.Case) {
	o := testvec.Arg[*jsonx.Object](c, 0)
	in := RenderPrefixInput{APIKey: str(o, "apiKey"), APIKeyName: str(o, "apiKeyName"), Configuration: obj(o, "configuration"), Agent: str(o, "agent"), ExtensionPath: str(o, "extensionPath")}
	if str(c.Raw, "symbol") == "renderShellPrefix" {
		c.Check(RenderShellPrefix(in))
	} else {
		c.Check(RenderPowerShellPrefix(in))
	}
}

type failure struct{ name, msg string }

func (e failure) ErrorName() string { return e.name }
func (e failure) Error() string     { return e.msg }

type tracedError struct {
	failure
	stack string
}

func (e tracedError) Stack() string { return e.stack }
func diagnosticsVector(c *testvec.Case) {
	if str(c.Raw, "symbol") == "withFreshToken" {
		attempts := 0
		_, err := withFreshToken(bytes.NewReader(make([]byte, 32*5)), func(string) (*AgentSetupRecord, error) {
			attempts++
			return nil, errors.New("insert failed")
		})
		c.Diff("attempts", c.Raw.Field("attempts"), attempts)
		c.CheckError(err)
		return
	}
	o := testvec.Arg[*jsonx.Object](c, 0)
	v, ok := o.Get("value")
	if !ok {
		v = tracedError{failure{"DbError", "test"}, str(o, "stack")}
	}
	c.Check(publicErrorDiagnostics(v, testvec.Arg[string](c, 1)), nil)
}

type mockAssets struct {
	data []byte
	err  error
	path string
}

func (f *mockAssets) ReadFile(path string) ([]byte, error) {
	if file, ok := strings.CutPrefix(path, "<package>/installers/"); ok {
		return installerFiles.ReadFile("assets/installers/" + file)
	}
	if path != f.path {
		return nil, fmt.Errorf("unexpected path %s", path)
	}
	return f.data, f.err
}
func (f *mockAssets) WriteFile(path string, b []byte, _ fs.FileMode) error {
	f.path, f.data = path, b
	return nil
}
func lines(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func generateVector(c *testvec.Case) {
	switch str(c.Raw, "symbol") {
	case "findBoundary":
		c.Check(findBoundary(testvec.Arg[string](c, 0), testvec.Arg[string](c, 1), testvec.IntArg(c, 2), testvec.Arg[string](c, 3)))
	case "renderSection":
		o := testvec.Arg[*jsonx.Object](c, 0)
		s := section{Name: str(o, "name"), Start: str(o, "start"), Append: str(o, "append")}
		if end, ok := o.String("end"); ok {
			s.End = &end
		}
		c.Check(renderSection(s, sourceByName))
	case "typescriptString":
		c.Check(typescriptString(testvec.Arg[string](c, 0)), nil)
	case "arguments_":
		var stdout, stderr strings.Builder
		files := &mockAssets{}
		switch str(c.Raw, "actual") {
		case "exact", "changed":
			_, err := GenerateAssets("<package>", nil, files, io.Discard, io.Discard)
			must(c, err)
			if str(c.Raw, "actual") == "changed" {
				files.data = append(files.data, '\n')
			}
		case "ENOENT":
			files.path = "<package>/src/script-assets.generated.ts"
			files.err = fs.ErrNotExist
		case "EACCES":
			files.path = "<package>/src/script-assets.generated.ts"
			files.err = errors.New("EACCES")
		}
		args := stringsOf(testvec.Arg[*jsonx.Array](c, 0))
		exit, err := GenerateAssets("<package>", args, files, &stdout, &stderr)
		out := object("stdout", lines(stdout.String()), "stderr", lines(stderr.String()))
		if len(args) == 0 {
			digest := fmt.Sprintf("%x", sha256.Sum256(files.data))
			c.Diff("generated sha256", obj(obj(c.Raw, "result"), "write").Field("sha256"), digest)
			out.Set("write", object("path", files.path, "byteLength", len(files.data), "sha256", digest))
		}
		if exit != 0 {
			out.Set("exit", exit)
		}
		if err != nil {
			value := object("name", testvec.ErrorName(err))
			if err == files.err {
				value.Set("code", err.Error())
			}
			value.Set("message", err.Error())
			out.Set("error", value)
		}
		c.Check(out, nil)
	default:
		c.Fatal("unknown generator case")
	}
}
