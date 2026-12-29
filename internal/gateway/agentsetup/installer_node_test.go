//go:build integration

package agentsetup

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func runInstallerNode(t *testing.T, module, script string) {
	t.Helper()
	node, err := exec.LookPath("node")
	must(t, err)
	home := t.TempDir()
	source, err := installerFiles.ReadFile("assets/installers/node/" + module)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(home, module), source, 0600))
	cmd := exec.Command(node, "--input-type=module", "-e", script)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, "PATH=" + home}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node %s: %v\n%s", module, err, output)
	}
}

func TestInstallerNodeJSONC(t *testing.T) {
	const setup = `
import assert from 'node:assert/strict';
import { updateDefaultModel, updatePiSettings, updatePiAuth, JsoncRefusalError } from './jsonc-edit.mjs';
const settings = {
  provider: 'work', modelId: null, thinkingLevel: 'max',
  retry: { enabled: false, maxRetries: 0 }
};
`
	t.Run("defaults", func(t *testing.T) {
		runInstallerNode(t, "jsonc-edit.mjs", setup+`
const src = '{\n  // colors\n  "theme": "dark",\n  "defaultProvider": "home",\n  "defaultModel": "first"\n}\n';
assert.equal(updateDefaultModel(src, null, 'work'), src);
const chosen = updateDefaultModel(src, 'second', 'work');
assert.equal(chosen, src.replace('"home"', '"work"').replace('"first"', '"second"'));
const cleared = updateDefaultModel(chosen, null, 'work');
assert.doesNotMatch(cleared, /defaultProvider|defaultModel/);
assert.match(cleared, /"theme": "dark"/);
`)
	})
	t.Run("settings", func(t *testing.T) {
		runInstallerNode(t, "jsonc-edit.mjs", setup+`
const src = '\uFEFF{\r\n  // preferences\r\n  "defaultThinkingLevel": "low",\r\n  "retry": {"enabled": true, "maxRetries": 3, "baseDelayMs": 500,},\r\n  "theme": "dark",\r\n}\r\n';
assert.equal(updatePiSettings(src, settings),
  src.replace('"low"', '"max"').replace('true', 'false').replace(': 3,', ': 0,'));
`)
	})
	t.Run("refuseRetry", func(t *testing.T) {
		runInstallerNode(t, "jsonc-edit.mjs", setup+`
for (const src of ['{"retry":null}', '{"retry":"on"}', '{"retry":{},"retry":{}}',
                   '{"retry":{"enabled":true,"enabled":false}}']) {
  assert.throws(() => updatePiSettings(src, settings), JsoncRefusalError, src);
}
`)
	})
	t.Run("auth", func(t *testing.T) {
		runInstallerNode(t, "jsonc-edit.mjs", setup+`
const original = { openai: { type: 'oauth', access: 'sample' }, home: { type: 'api_key', key: 'local' } };
const added = updatePiAuth(JSON.stringify(original), 'work', '!sample$KEY');
assert.deepEqual(JSON.parse(added), { ...original, work: { type: 'api_key', key: '$!sample$$KEY' } });
const rotated = updatePiAuth(added, 'work', 'next$KEY');
assert.deepEqual(JSON.parse(rotated), { ...original, work: { type: 'api_key', key: 'next$$KEY' } });
for (const src of ['[]', 'null', '{', '{"work":{},"work":{}}']) {
  assert.throws(() => updatePiAuth(src, 'work', 'sample'), JsoncRefusalError, src);
}
`)
	})
}

func TestInstallerNodePiInstallation(t *testing.T) {
	const setup = `
import assert from 'node:assert/strict';
import { chmodSync, mkdirSync, symlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { getLegacyNpmPrefix } from './pi-installation.mjs';
const prefix = process.cwd();
function install(root) {
  const name = '@mariozechner/pi-coding-agent';
  const pkg = join(root, 'node_modules', name);
  mkdirSync(join(pkg, 'dist'), { recursive: true });
  writeFileSync(join(pkg, 'package.json'), JSON.stringify({ name, bin: { pi: 'dist/cli.js' } }));
  for (const file of ['cli.js', 'other.js']) writeFileSync(join(pkg, 'dist', file), '', { mode: 0o755 });
  return pkg;
}
`
	t.Run("unixGlobal", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix symlink")
		}
		runInstallerNode(t, "pi-installation.mjs", setup+`
const pkg = install(join(prefix, 'lib'));
mkdirSync('bin');
symlinkSync(join(pkg, 'dist/cli.js'), 'bin/pi');
assert.equal(getLegacyNpmPrefix('bin/pi'), prefix);
`)
	})
	t.Run("unixOtherLaunchers", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix symlink")
		}
		runInstallerNode(t, "pi-installation.mjs", setup+`
mkdirSync('bin');
writeFileSync('bin/plain', '', { mode: 0o755 });
assert.equal(getLegacyNpmPrefix('bin/plain'), null);
const local = install(prefix);
mkdirSync('node_modules/.bin');
symlinkSync(join(local, 'dist/cli.js'), 'node_modules/.bin/pi');
assert.equal(getLegacyNpmPrefix('node_modules/.bin/pi'), null);
const globalPkg = install(join(prefix, 'lib'));
symlinkSync(join(globalPkg, 'dist/other.js'), 'bin/pi');
assert.equal(getLegacyNpmPrefix('bin/pi'), null);
`)
	})
	t.Run("windowsShim", func(t *testing.T) {
		runInstallerNode(t, "pi-installation.mjs", setup+`
install(prefix);
for (const target of ['cli.js', 'cli.js.old', 'other.js']) {
  writeFileSync('pi.cmd', '@node "%dp0%\\node_modules\\@mariozechner\\pi-coding-agent\\dist\\' + target + '" %*\r\n');
  assert.equal(getLegacyNpmPrefix('pi.cmd'), target === 'cli.js' ? prefix : null, target);
}
`)
	})
	t.Run("inaccessiblePackage", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("requires non-root Unix permissions")
		}
		runInstallerNode(t, "pi-installation.mjs", setup+`
const pkg = install(prefix);
writeFileSync('pi.cmd', '');
chmodSync(pkg, 0);
try {
  assert.throws(() => getLegacyNpmPrefix('pi.cmd'), { code: 'EACCES' });
} finally {
  chmodSync(pkg, 0o700);
}
`)
	})
}
