package agentsetup

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

type sourceFS struct {
	mu    sync.Mutex
	reads map[string]int
	files map[string]string
	mode  fs.FileMode
}

func (f *sourceFS) ReadFile(name string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads[name]++
	data, ok := f.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(data), nil
}

func (f *sourceFS) WriteFile(name string, data []byte, mode fs.FileMode) error {
	f.files[name] = string(data)
	f.mode = mode
	return nil
}

func TestGenerateReadsEverySourceBeforeArguments(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := &sourceFS{reads: map[string]int{}}
		_, err := GenerateAssets("pkg", []string{"--bad"}, f, io.Discard, io.Discard)
		synctest.Wait()
		if err != fs.ErrNotExist || f.mode != 0 || len(f.reads) != 25 {
			t.Fatalf("reads=%d mode=%o err=%v", len(f.reads), f.mode, err)
		}
		for _, fragment := range SetupScriptSourceFragments {
			if f.reads[filepath.Join("pkg", fragment.File)] != 1 {
				t.Errorf("expected a single read of %s", fragment.File)
			}
		}
	})
}

func TestGenerateChecksCurrentFragments(t *testing.T) {
	t.Parallel()
	f := &sourceFS{reads: map[string]int{}, files: map[string]string{}}
	for _, fragment := range SetupScriptSourceFragments {
		f.files[filepath.Join("pkg", fragment.File)] = "sample\n# --- run\n_install_brew_cask() {\nfunction Get-SetupPlatform\n# Rollback retains\n# Inherit stdout/stderr\n# Captured commands are noninteractive\n"
	}
	source := filepath.Join("pkg", "installers", "bash", "common", "output.sh")
	f.files[source] = "first"
	run := func(want int, args ...string) {
		t.Helper()
		status, err := GenerateAssets("pkg", args, f, io.Discard, io.Discard)
		if status != want || err != nil {
			t.Fatalf("status=%d err=%v", status, err)
		}
	}
	run(0)
	path := filepath.Join("pkg", "src", "script-assets.generated.ts")
	before := f.files[path]
	if f.mode != 0666 || !strings.Contains(before, "SETUP_BASH_COMMON = 'first\\n") {
		t.Fatalf("mode=%o or unexpected common body", f.mode)
	}
	run(0, "--check")
	f.files[source] = "second"
	run(1, "--check")
	if f.files[path] != before {
		t.Fatal("check changed the generated file")
	}
	run(0)
	if !strings.Contains(f.files[path], "SETUP_BASH_COMMON = 'second\\n") {
		t.Fatal("common body did not change")
	}
	f.files[filepath.Join("pkg", "installers", "bash", "common", "main.sh")] = "no marker"
	_, err := GenerateAssets("pkg", nil, f, io.Discard, io.Discard)
	if err == nil || err.Error() != `SETUP_BASH_COMMON_MAIN does not contain boundary "# --- run"` {
		t.Fatalf("boundary error: %v", err)
	}
}

func TestGeneratorFormat(t *testing.T) {
	t.Parallel()
	fragments := []SourceFragment{{File: "a.sh", Name: "A", Source: "a'b"}, {File: "b.ps1", Name: "B", Source: "B"}}
	if fileList(fragments) != "// - a.sh\n// - b.ps1" || sourceFragments(fragments) != "  ['a.sh', A],\n  ['b.ps1', B]," {
		t.Fatal("unexpected fragment lines")
	}
	text := generatedAssets(fragments, "a'b\n", "B")
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	if len(text) != 493 || digest != "73dd07a1830e6d07f6c0c1da6780e2bc027a4fd3dca77239f13f3539b0986854" {
		t.Fatalf("size=%d digest=%s", len(text), digest)
	}
}

func TestExplicitEmptySectionEnd(t *testing.T) {
	t.Parallel()
	end := ""
	result, err := renderSection(section{Name: "A", End: &end, Append: "!"}, map[string]string{"A": "sample"})
	if err != nil || result != "!" {
		t.Fatalf("result=%q err=%v", result, err)
	}
}

func TestFragmentFailureReturnsWhileReadPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		done := make(chan error, 1)
		go func() {
			_, _, err := loadFragments(func(file string) ([]byte, error) {
				if file == SetupScriptSourceFragments[0].File {
					return nil, fs.ErrNotExist
				}
				<-release
				return nil, nil
			})
			done <- err
		}()
		synctest.Wait()
		select {
		case err := <-done:
			if err != fs.ErrNotExist {
				t.Fatal(err)
			}
		default:
			t.Error("fragment failure waited for pending reads")
		}
	})
}
