// Package agentsetup serves short-lived setup scripts for an authenticated user's API key.
package agentsetup

import (
	"embed"
	"fmt"
	"strings"

	"golang.org/x/text/encoding/unicode"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

//go:embed assets/installers
var installerFiles embed.FS

type section struct {
	Name, File    string
	Start, Append string
	End           *string
}

type scriptSource struct {
	common, agents []section
}

func source(language, file string) section {
	stem, _, _ := strings.Cut(file, ".")
	name := strings.ToUpper(strings.NewReplacer("/", "_", "-", "_").Replace(language + "_" + stem))
	return section{Name: "SETUP_" + name, File: "installers/" + language + "/" + file}
}

func common(language, file, start, end, appendText string) section {
	s := source(language, "common/"+file)
	s.Start, s.Append = start, appendText
	if end != "" {
		s.End = &end
	}
	return s
}

func agentFiles(language, ext string) []section {
	var result []section
	for _, agent := range []string{"claude", "codex", "omp", "pi"} {
		result = append(result, source(language, agent+ext))
	}
	return result
}

var scriptSources = []scriptSource{
	{common: []section{
		common("bash", "output.sh", "", "", "\n"),
		common("bash", "main.sh", "", "# --- run", ""),
		common("bash", "process.sh", "", "", "\n"),
		common("bash", "jq.sh", "", "", "\n"),
		common("bash", "cli.sh", "", "_install_brew_cask() {", ""),
		common("bash", "managed-file.sh", "", "", "\n"),
		common("bash", "cli.sh", "_install_brew_cask() {", "", ""),
		common("bash", "main.sh", "# --- run", "", ""),
	}, agents: agentFiles("bash", ".sh")},
	{common: []section{
		common("powershell", "output.ps1", "", "", ""),
		common("powershell", "platform.ps1", "", "function Get-SetupPlatform", ""),
		common("powershell", "json-document.ps1", "", "", "\n"),
		common("powershell", "main.ps1", "", "# --- run", ""),
		common("powershell", "managed-file.ps1", "", "# Rollback retains", ""),
		common("powershell", "process.ps1", "", "# Inherit stdout/stderr", ""),
		common("powershell", "platform.ps1", "function Get-SetupPlatform", "", "\n"),
		common("powershell", "process.ps1", "# Inherit stdout/stderr", "# Captured commands are noninteractive", ""),
		common("powershell", "cli.ps1", "", "", "\n"),
		common("powershell", "managed-file.ps1", "# Rollback retains", "", "\n"),
		common("powershell", "process.ps1", "# Captured commands are noninteractive", "", ""),
		common("powershell", "main.ps1", "# --- run", "", ""),
	}, agents: agentFiles("powershell", ".ps1")},
}

var extraSections = []section{
	source("node", "jsonc-edit.mjs"), source("node", "pi-installation.mjs"),
	source("node", "omp-extension.js"), source("node", "pi-extension.js"),
}

func allSections() []section {
	var result []section
	for _, script := range scriptSources {
		result = append(result, script.common...)
		result = append(result, script.agents...)
	}
	return append(result, extraSections...)
}

type SourceFragment struct{ File, Name, Source string }

func sourceFiles(sections []section) ([]SourceFragment, error) {
	names := make(map[string]string)
	var result []SourceFragment
	for _, s := range sections {
		if file, ok := names[s.Name]; ok {
			if file != s.File {
				return nil, fmt.Errorf("%s maps to both %s and %s", s.Name, file, s.File)
			}
			continue
		}
		names[s.Name] = s.File
		result = append(result, SourceFragment{File: s.File, Name: s.Name})
	}
	return result, nil
}

func loadFragments(read func(string) ([]byte, error)) ([]SourceFragment, map[string]string, error) {
	fragments, err := sourceFiles(allSections())
	if err != nil {
		return nil, nil, err
	}
	done := make(chan error, len(fragments))
	for i, f := range fragments {
		go func() {
			data, err := read(f.File)
			if err == nil {
				fragments[i].Source, err = unicode.UTF8.NewDecoder().String(string(data))
			}
			done <- err
		}()
	}
	for range fragments {
		if err := <-done; err != nil {
			return nil, nil, err
		}
	}
	byName := make(map[string]string, len(fragments))
	for _, f := range fragments {
		byName[f.Name] = f.Source
	}
	return fragments, byName, nil
}

func embeddedFragments() ([]SourceFragment, map[string]string) {
	fragments, byName, err := loadFragments(func(file string) ([]byte, error) { return installerFiles.ReadFile("assets/" + file) })
	if err != nil {
		panic(err)
	}
	return fragments, byName
}

var SetupScriptSourceFragments, sourceByName = embeddedFragments()

func findBoundary(text, boundary string, from int, name string) (int, error) {
	i := jsonx.IndexOf(text, boundary, from)
	if i < 0 {
		return 0, fmt.Errorf("%s does not contain boundary %s", name, jsonx.Quote(boundary))
	}
	return i, nil
}

func renderSection(s section, sources map[string]string) (string, error) {
	text, ok := sources[s.Name]
	if !ok {
		return "", fmt.Errorf("source not loaded for %s", s.Name)
	}
	start, end := 0, jsonx.UTF16Len(text)
	var err error
	if s.Start != "" {
		start, err = findBoundary(text, s.Start, 0, s.Name)
		if err != nil {
			return "", err
		}
	}
	if s.End != nil {
		end, err = findBoundary(text, *s.End, start, s.Name)
		if err != nil {
			return "", err
		}
	}
	return jsonx.Slice(text, start, end) + s.Append, nil
}

func commonBody(script scriptSource, sources map[string]string) (string, error) {
	var b strings.Builder
	for _, s := range script.common {
		part, err := renderSection(s, sources)
		if err != nil {
			return "", err
		}
		b.WriteString(part)
	}
	return b.String(), nil
}

func embeddedCommon(script scriptSource) string {
	body, err := commonBody(script, sourceByName)
	if err != nil {
		panic(err)
	}
	return body
}

var (
	SetupBashCommonOutput             = sourceByName["SETUP_BASH_COMMON_OUTPUT"]
	SetupBashCommonMain               = sourceByName["SETUP_BASH_COMMON_MAIN"]
	SetupBashCommonProcess            = sourceByName["SETUP_BASH_COMMON_PROCESS"]
	SetupBashCommonJQ                 = sourceByName["SETUP_BASH_COMMON_JQ"]
	SetupBashCommonCLI                = sourceByName["SETUP_BASH_COMMON_CLI"]
	SetupBashCommonManagedFile        = sourceByName["SETUP_BASH_COMMON_MANAGED_FILE"]
	SetupBashClaude                   = sourceByName["SETUP_BASH_CLAUDE"]
	SetupBashCodex                    = sourceByName["SETUP_BASH_CODEX"]
	SetupBashOmp                      = sourceByName["SETUP_BASH_OMP"]
	SetupBashPi                       = sourceByName["SETUP_BASH_PI"]
	SetupPowerShellCommonOutput       = sourceByName["SETUP_POWERSHELL_COMMON_OUTPUT"]
	SetupPowerShellCommonPlatform     = sourceByName["SETUP_POWERSHELL_COMMON_PLATFORM"]
	SetupPowerShellCommonJSONDocument = sourceByName["SETUP_POWERSHELL_COMMON_JSON_DOCUMENT"]
	SetupPowerShellCommonMain         = sourceByName["SETUP_POWERSHELL_COMMON_MAIN"]
	SetupPowerShellCommonManagedFile  = sourceByName["SETUP_POWERSHELL_COMMON_MANAGED_FILE"]
	SetupPowerShellCommonProcess      = sourceByName["SETUP_POWERSHELL_COMMON_PROCESS"]
	SetupPowerShellCommonCLI          = sourceByName["SETUP_POWERSHELL_COMMON_CLI"]
	SetupPowerShellClaude             = sourceByName["SETUP_POWERSHELL_CLAUDE"]
	SetupPowerShellCodex              = sourceByName["SETUP_POWERSHELL_CODEX"]
	SetupPowerShellOmp                = sourceByName["SETUP_POWERSHELL_OMP"]
	SetupPowerShellPi                 = sourceByName["SETUP_POWERSHELL_PI"]
	SetupBashCommon                   = embeddedCommon(scriptSources[0])
	SetupPowerShellCommon             = embeddedCommon(scriptSources[1])
	SetupNodeJSONCEdit                = sourceByName["SETUP_NODE_JSONC_EDIT"]
	SetupNodePiInstallation           = sourceByName["SETUP_NODE_PI_INSTALLATION"]
	SetupNodeOmpExtension             = sourceByName["SETUP_NODE_OMP_EXTENSION"]
	SetupNodePiExtension              = sourceByName["SETUP_NODE_PI_EXTENSION"]
)

func bashNodeHelper(name, file, text string) string {
	return "\n" + name + "() {\n  cat <<'EOF' > \"$SETUP_TMPDIR/" + file + "\"\n" + text + "\nEOF\n}\n"
}
func powerShellNodeHelper(name, file, text string) string {
	return "\nfunction " + name + " {\n  $target = Join-Path $script:PiTmpDir '" + file + "'\n  $content = @'\n" + text + "\n'@\n  [System.IO.File]::WriteAllText($target, $content, (New-Object Text.UTF8Encoding($false)))\n}\n"
}

var bashPiPrelude = bashNodeHelper("_write_jsonc_editor", "jsonc-edit.mjs", SetupNodeJSONCEdit) +
	bashNodeHelper("_write_pi_installation_checker", "pi-installation.mjs", SetupNodePiInstallation)
var powerShellPiPrelude = powerShellNodeHelper("Write-SetupJsoncEditor", "jsonc-edit.mjs", SetupNodeJSONCEdit) +
	powerShellNodeHelper("Write-SetupPiInstallationChecker", "pi-installation.mjs", SetupNodePiInstallation)

var SetupScriptBodies = scriptBodies()

func scriptBodies() map[string]map[string]string {
	result := make(map[string]map[string]string)
	for i, s := range scriptSources[0].agents {
		agent := strings.ToLower(strings.TrimPrefix(s.Name, "SETUP_BASH_"))
		sh, ps := SetupBashCommon, SetupPowerShellCommon
		if agent == "pi" {
			sh += bashPiPrelude
			ps += powerShellPiPrelude
		}
		result[agent] = map[string]string{"sh": sh + sourceByName[s.Name], "ps1": ps + sourceByName[scriptSources[1].agents[i].Name]}
	}
	return result
}
