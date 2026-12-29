# gateway/agent-setup/runtime

Agent Setup installer scripts, script prefix rendering, lease tokens, public routes, and management routes. The Go package is `internal/gateway/agentsetup`. See [gateway-agent-setup-shared.md](gateway-agent-setup-shared.md) for configuration schemas, `normalizeAgentSetupEndpoint`, and the repository interface.

Contents — [1. Vectors](#1-vectors), [2. Dependencies](#2-dependencies), [3. Static assets](#3-static-assets), [4. script-assets.ts](#4-script-assetsts), [5. render.ts](#5-renderts), [6. token.ts](#6-tokents), [7. wire.ts](#7-wirets), [8. routes.ts](#8-routests), [9. Installer and server contract](#9-installer-and-server-contract)

## 1. Vectors

Vectors live in `internal/gateway/agentsetup/testdata/vectors/`.

| File | Contents |
|---|---|
| `generateAssets.json` | Generator command line and local functions. Arguments are argv without the first two entries. actual represents file state or a mock read error. Writes record absolute paths (`<package>` denotes the package root) and UTF-8 digests. stdout and stderr are recorded by line. exit indicates explicit termination and error indicates an uncaught exception |
| `diagnostics.json` | For `publicErrorDiagnostics`, if the first argument has value, throw that value directly. Otherwise construct an Error named DbError with message test and stack set from input or undefined. The second argument is the token. `withFreshToken` uses a substitute insert that throws a plain Error. attempts counts calls |
| `scriptAssets.json` | Lengths and SHA-256 for each asset constant, common body, and `SETUP_SCRIPT_BODIES` use `{utf16Length, byteLength, sha256}`, hashing UTF-8 bytes. For `SETUP_SCRIPT_SOURCE_FRAGMENTS`, `result` lists `[file, constant name]` pairs |
| `renderShellPrefix.json`, `renderPowerShellPrefix.json` | `args[0]` is a `RenderPrefixInput` |
| `generateAgentSetupToken.json` | Extra field `random` holds 32 bytes returned by the CSPRNG |
| `AGENT_SETUP_TOKEN_PREFIX_PATTERN.json` | Result of anchoring the pattern with `^` and `$` and matching against `args[0]` |
| `agentSetupCreateBody.json`, `agentSetupUpdateBody.json`, `agentSetupHeartbeatBody.json` | `result` is `{success, data}` or `{success, issues, errorMessage}` |
| `routes.json` | HTTP scenarios described below |

Each `routes.json` entry has the following fields.

| Field | Meaning |
|---|---|
| `now` | Initial scenario clock in Unix milliseconds. A step `{"advance": n}` advances the clock by n milliseconds |
| `users` | Ids for which `userExists` returns true |
| `keys` | Map from key id to `{userId, name, secret}`. `resolveApiKey` returns a value only for the owning user |
| `selectable` | Return value of `listSelectableApiKeyIds` |
| `rows`, `rowsAfter` | Repository records at the start and end |
| `collide` | The first n calls to `insertForUser` throw `AgentSetupTokenCollisionError` |
| `fail` | Error (`{name?, message}`) or non-Error value (`{thrown}`) thrown by repository read methods |
| `steps` | `{request, response, stderr?}` or `{advance}` |

The current user is always 2. For token i generated in a scenario (zero-based), random byte j is `(i*37 + j*11 + 1) & 255` for j from 0 through 31. During `insertForUser` the test repository deletes other expired records for the same user, matching the trigger in [gateway-repo-accounts.md](gateway-repo-accounts.md).

The app mounts public routes at `/api/setup`, followed by middleware that marks responses, then management routes also mounted at `/api/setup`. A true `response.reachedDownstream` means the request passed beyond the public routes. `onError` represents `HTTPException` as `{"$httpException": {status, message}}` and other errors as 500 with `{"$unhandled": {name, message}}`. Both shapes are specific to vectors. Response headers are recorded in name order, independent of wire order.

`response.body` is text. Scripts longer than 2000 characters use `{prefix, then, utf16Length, byteLength, sha256}`. The full body consists of `prefix` followed by the asset named by `then`. `stderr` contains the arguments to one error log call, with stack frames replaced by `<frames>`.

## 2. Dependencies

- `gateway/agent-setup/shared` supplies `agentSetupConfigurationSchema`, `defaultAgentSetupConfiguration`, `resolveAgentSetupProvider`, `AgentSetupTokenCollisionError`, `AgentSetupRepository`, `AgentSetupRecord`, `AgentSetupMutation`, and `AgentSetupRenewal`. `index.ts` re-exports the last five unchanged as `AgentSetupMutation`, `AgentSetupRecord`, `AgentSetupRenewal`, `AgentSetupRepository`, and `AgentSetupTokenCollisionError`, along with both route factories.
- For `@hono/zod-validator` and Hono behavior, see the shared rules in [zod-behavior.md](zod-behavior.md#failure-responses) and [gateway-control-plane.md](gateway-control-plane.md).
- For injection and mounting locations, see [gateway-control-plane.md](gateway-control-plane.md#7-agent-setupts) under `agent-setup.ts`.

JavaScript behavior includes `JSON.stringify`, `Number.prototype.toString`, `String.prototype.replace`, `decodeURI` and `decodeURIComponent`, and CSPRNG.

## 3. Static assets

Asset constants in `src/script-assets.generated.ts` hold the original UTF-8 text. Source files are preserved byte for byte in `internal/gateway/agentsetup/assets/installers/` for `go:embed`. All files use UTF-8, LF line endings, and no BOM. Preserve formatting and line endings exactly. Setting `.gitattributes` to enforce `-text` prevents checkout conversions.

The following table maps asset constants to files in `SETUP_SCRIPT_SOURCE_FRAGMENTS` order.

| Constant | File |
|---|---|
| `SETUP_BASH_COMMON_OUTPUT` | `installers/bash/common/output.sh` |
| `SETUP_BASH_COMMON_MAIN` | `installers/bash/common/main.sh` |
| `SETUP_BASH_COMMON_PROCESS` | `installers/bash/common/process.sh` |
| `SETUP_BASH_COMMON_JQ` | `installers/bash/common/jq.sh` |
| `SETUP_BASH_COMMON_CLI` | `installers/bash/common/cli.sh` |
| `SETUP_BASH_COMMON_MANAGED_FILE` | `installers/bash/common/managed-file.sh` |
| `SETUP_BASH_CLAUDE` | `installers/bash/claude.sh` |
| `SETUP_BASH_CODEX` | `installers/bash/codex.sh` |
| `SETUP_BASH_OMP` | `installers/bash/omp.sh` |
| `SETUP_BASH_PI` | `installers/bash/pi.sh` |
| `SETUP_POWERSHELL_COMMON_OUTPUT` | `installers/powershell/common/output.ps1` |
| `SETUP_POWERSHELL_COMMON_PLATFORM` | `installers/powershell/common/platform.ps1` |
| `SETUP_POWERSHELL_COMMON_JSON_DOCUMENT` | `installers/powershell/common/json-document.ps1` |
| `SETUP_POWERSHELL_COMMON_MAIN` | `installers/powershell/common/main.ps1` |
| `SETUP_POWERSHELL_COMMON_MANAGED_FILE` | `installers/powershell/common/managed-file.ps1` |
| `SETUP_POWERSHELL_COMMON_PROCESS` | `installers/powershell/common/process.ps1` |
| `SETUP_POWERSHELL_COMMON_CLI` | `installers/powershell/common/cli.ps1` |
| `SETUP_POWERSHELL_CLAUDE` | `installers/powershell/claude.ps1` |
| `SETUP_POWERSHELL_CODEX` | `installers/powershell/codex.ps1` |
| `SETUP_POWERSHELL_OMP` | `installers/powershell/omp.ps1` |
| `SETUP_POWERSHELL_PI` | `installers/powershell/pi.ps1` |
| `SETUP_NODE_JSONC_EDIT` | `installers/node/jsonc-edit.mjs` |
| `SETUP_NODE_PI_INSTALLATION` | `installers/node/pi-installation.mjs` |
| `SETUP_NODE_OMP_EXTENSION` | `installers/node/omp-extension.js` |
| `SETUP_NODE_PI_EXTENSION` | `installers/node/pi-extension.js` |

`SETUP_SCRIPT_SOURCE_FRAGMENTS` lists `[file, content]` pairs from the table above.

### Common bodies

`SETUP_BASH_COMMON` and `SETUP_POWERSHELL_COMMON` concatenate the following fragments in sequence. Each fragment spans the source file from `Start marker` (inclusive) to `End marker` (exclusive), defaulting to the beginning and end of the file respectively. The `Append` column gives text appended after the fragment. Use the first occurrence of the start marker and the first occurrence of the end marker searched from that start position.

`SETUP_BASH_COMMON` uses the following fragments.

| Order | File (`installers/bash/common/`) | Start marker | End marker | Append |
|---|---|---|---|---|
| 1 | `output.sh` | | | LF |
| 2 | `main.sh` | | `# --- run` | |
| 3 | `process.sh` | | | LF |
| 4 | `jq.sh` | | | LF |
| 5 | `cli.sh` | | `_install_brew_cask() {` | |
| 6 | `managed-file.sh` | | | LF |
| 7 | `cli.sh` | `_install_brew_cask() {` | | |
| 8 | `main.sh` | `# --- run` | | |

`SETUP_POWERSHELL_COMMON` uses the following fragments.

| Order | File (`installers/powershell/common/`) | Start marker | End marker | Append |
|---|---|---|---|---|
| 1 | `output.ps1` | | | |
| 2 | `platform.ps1` | | `function Get-SetupPlatform` | |
| 3 | `json-document.ps1` | | | LF |
| 4 | `main.ps1` | | `# --- run` | |
| 5 | `managed-file.ps1` | | `# Rollback retains` | |
| 6 | `process.ps1` | | `# Inherit stdout/stderr` | |
| 7 | `platform.ps1` | `function Get-SetupPlatform` | | LF |
| 8 | `process.ps1` | `# Inherit stdout/stderr` | `# Captured commands are noninteractive` | |
| 9 | `cli.ps1` | | | LF |
| 10 | `managed-file.ps1` | `# Rollback retains` | | LF |
| 11 | `process.ps1` | `# Captured commands are noninteractive` | | |
| 12 | `main.ps1` | `# --- run` | | |

### `scripts/generate-assets.ts`

The baseline uses a script to write assets as TypeScript constants. In Go, `go:embed` and concatenation during package initialization serve the same purpose. Verify results against `scriptAssets.json`. Symbol behavior follows.

| Symbol | Behavior |
|---|---|
| `HERE`, `PACKAGE_ROOT`, `GENERATED_PATH` | Script directory, its parent (package root), and `<package root>/src/script-assets.generated.ts` |
| `scriptSources` | Keys `bash` and `powershell` each have `common` (the two fragment tables above) and `agents` (four agent files in order claude, codex, omp, pi) |
| `extraSections` | Four `SETUP_NODE_*` assets in asset table order |
| `allSections` | Concatenate bash common and agents, powershell common and agents, then `extraSections` |
| `sourceFiles` | Map constant names to files in first-seen order. Throw `<name> maps to both <existing> and <file>` if one name maps to two files |
| `sourceByName` | Read all UTF-8 content concurrently in sourceFiles order, producing a Map with the same insertion order. Propagate read failures unchanged |
| `findBoundary(source, boundary, from, name)` | Search with String.indexOf starting at from and return the UTF-16 code unit position. Throw `<name> does not contain boundary <boundary as JSON>` if absent |
| `renderSection(section)` | Extract and append as described above. Throw `source not loaded for <name>` if the asset is unloaded |
| `typescriptString(value)` | Take JSON.stringify text and strip only the outer double quotes, preserving escaped double quotes inside. Prefix each single quote with a backslash, then enclose in single quotes |
| `sourceConstants`, `commonConstants`, `sourceFragments`, `fileList`, `expected` | Generate per-file exported constants in sourceFiles order and two common body constants, separating declarations with two LFs. Each sourceFragments line has two spaces of indentation, a tuple of path literal and constant name, and a trailing comma. fileList lists one path per line in the same order. expected contains the generation notice with fileList, asset constants, common bodies, and the exported readonly sourceFragments table in original order, ending with one LF |
| `arguments_` | Command-line arguments. With none, write the generated file and print `Wrote <path>`. With `--check`, compare only. Print `script-assets.generated.ts is up to date.` on equality, or write two stderr lines and exit 1 on mismatch or missing file. Other arguments throw `generate-assets accepts only --check, received <arguments as JSON>` |

Argument validation follows all asset reads and concatenation. `--check` compares character by character. Only ENOENT counts as a missing file. Other read errors propagate. For stale or missing output, stderr prints the following lines in order.

```text
script-assets.generated.ts is out of date with the canonical installer fragments.
Run: pnpm --filter @floway-dev/gateway-agent-setup run generate-assets
```

## 4. script-assets.ts

`ScriptAgent` accepts `claude`, `codex`, `pi`, `omp`. `ScriptLanguage` accepts `sh` and `ps1`.

`SETUP_SCRIPT_BODIES[agent][language]` contains fixed bodies.

| agent | `sh` | `ps1` |
|---|---|---|
| `claude`, `codex`, `omp` | `SETUP_BASH_COMMON` followed by the agent's bash asset | `SETUP_POWERSHELL_COMMON` followed by the agent's PowerShell asset |
| `pi` | `SETUP_BASH_COMMON`, `BASH_PI_PRELUDE`, `SETUP_BASH_PI` | `SETUP_POWERSHELL_COMMON`, `POWERSHELL_PI_PRELUDE`, `SETUP_POWERSHELL_PI` |

Each prelude concatenates two helper function definitions. The first helper writes `jsonc-edit.mjs` containing `SETUP_NODE_JSONC_EDIT`. The second writes `pi-installation.mjs` containing `SETUP_NODE_PI_INSTALLATION`. The table lists their names.

| Prelude | First | Second |
|---|---|---|
| `BASH_PI_PRELUDE` | `_write_jsonc_editor` | `_write_pi_installation_checker` |
| `POWERSHELL_PI_PRELUDE` | `Write-SetupJsoncEditor` | `Write-SetupPiInstallationChecker` |

`bashNodeHelper(name, file, source)` returns the following text starting with LF and ending with `}` and LF.

```text

<name>() {
  cat <<'EOF' > "$SETUP_TMPDIR/<file>"
<source>
EOF
}
```

`powerShellNodeHelper(name, file, source)` returns the following text with the same leading and trailing conventions.

```text

function <name> {
  $target = Join-Path $script:PiTmpDir '<file>'
  $content = @'
<source>
'@
  [System.IO.File]::WriteAllText($target, $content, (New-Object Text.UTF8Encoding($false)))
}
```

`source` is inserted verbatim with its own trailing LF, leaving a blank line before the end marker.

## 5. render.ts

`RenderPrefixInput` has the following fields.

| Field | Type | Description |
|---|---|---|
| `apiKey` | string | Key secret |
| `apiKeyName` | string | Key display name |
| `configuration` | `AgentSetupConfiguration` | |
| `agent` | `claude`, `codex`, `pi`, `omp` | |
| `extensionPath` | string | Only for `pi` and `omp` |

### Encoding helpers

| Function | Behavior |
|---|---|
| `assertNoNul(value)` | Throw `Error("cannot render a value containing a NUL character")` on U+0000 |
| `metadataValue(value)` | Replace each U+0001 through U+001F and U+007F with a space. Leave U+0000 for `assertNoNul` to report. Preserve U+0080 and above |
| `shellLiteral(value)` | Call `assertNoNul` first. Replace each `'` with `'\''` and enclose in `'`. Preserve all other characters including LF and TAB |
| `shellFlag(enabled)` | true becomes `1` and false becomes an empty string |
| `shellOptional(value)` | null or undefined becomes an empty string. Other values pass through |
| `shellOptionalNumber(value)` | null or undefined becomes an empty string. Other values use JavaScript Number text |
| `powerShellLiteral(value)` | Call `assertNoNul` first. Replace each `'` with `''` and enclose in `'` |
| `powerShellBool(value)` | `$true` or `$false` |
| `powerShellOptional(value)` | null becomes `$null`. Other values (including the empty string) use `powerShellLiteral` |
| `powerShellOptionalNumber(value)` | null or undefined becomes `$null`. Other values use unquoted Number text |

### `renderShellPrefix(input)`

Return `set +x` followed by one assignment per line. Every line ends in LF, including the last. Assignments use `<name>=<shellLiteral(value)>` with all values quoted.

### `renderPowerShellPrefix(input)`

Return `Set-PSDebug -Off` followed by one assignment per line with the same line endings. Assignments use `<name> = <value>`, leaving booleans, numbers, and `$null` unquoted.

### Assignment order

All agents emit the first two entries before their agent-specific section.

| Agent | Shell name | PowerShell name | Value | Shell encoding | PowerShell encoding |
|---|---|---|---|---|---|
| All | `SETUP_API_KEY` | `$SetupApiKey` | `apiKey` | Original value | literal |
| All | `SETUP_API_KEY_NAME` | `$SetupApiKeyName` | `metadataValue(apiKeyName)` | Original value | literal |
| claude | `SETUP_CLAUDE_MODEL` | `$SetupClaudeModel` | `claudeCode.model` | optional | optional |
| claude | `SETUP_CLAUDE_DEFAULT_FABLE_MODEL` | `$SetupClaudeDefaultFableModel` | `claudeCode.defaultFableModel` | optional | optional |
| claude | `SETUP_CLAUDE_DEFAULT_OPUS_MODEL` | `$SetupClaudeDefaultOpusModel` | `claudeCode.defaultOpusModel` | optional | optional |
| claude | `SETUP_CLAUDE_DEFAULT_SONNET_MODEL` | `$SetupClaudeDefaultSonnetModel` | `claudeCode.defaultSonnetModel` | optional | optional |
| claude | `SETUP_CLAUDE_DEFAULT_HAIKU_MODEL` | `$SetupClaudeDefaultHaikuModel` | `claudeCode.defaultHaikuModel` | optional | optional |
| claude | `SETUP_CLAUDE_EFFORT_LEVEL` | `$SetupClaudeEffortLevel` | `claudeCode.effortLevel` | optional | optional |
| claude | `SETUP_CLAUDE_CLEANUP_PERIOD_DAYS` | `$SetupClaudeCleanupPeriodDays` | `claudeCode.cleanupPeriodDays` | optional number | optional number |
| claude | `SETUP_CLAUDE_OPT_OUT_AI_ATTRIBUTION` | `$SetupClaudeOptOutAiAttribution` | `claudeCode.optOutAiAttribution` | flag | bool |
| claude | `SETUP_CLAUDE_DISABLE_AUTO_MEMORY` | `$SetupClaudeDisableAutoMemory` | `claudeCode.disableAutoMemory` | flag | bool |
| claude | `SETUP_CLAUDE_DISABLE_AGENT_VIEW` | `$SetupClaudeDisableAgentView` | `claudeCode.disableAgentView` | flag | bool |
| claude | `SETUP_CLAUDE_DISABLE_ARTIFACT` | `$SetupClaudeDisableArtifact` | `claudeCode.disableArtifact` | flag | bool |
| claude | `SETUP_CLAUDE_MODEL_DISCOVERY` | `$SetupClaudeModelDiscovery` | `claudeCode.modelDiscovery` | flag | bool |
| codex | `SETUP_CODEX_MODEL` | `$SetupCodexModel` | `codex.model` | optional | optional |
| codex | `SETUP_CODEX_REASONING_EFFORT` | `$SetupCodexReasoningEffort` | `codex.reasoningEffort` | optional | optional |
| pi, omp | `SETUP_PI_MODEL`, `SETUP_OMP_MODEL` | `$SetupPiModel`, `$SetupOmpModel` | `<agent>.model` | optional | optional |
| pi, omp | `SETUP_EXTENSION_PATH` | `$SetupExtensionPath` | `extensionPath` | Original value | literal |
| pi, omp | `SETUP_PI_PROVIDER`, `SETUP_OMP_PROVIDER` | `$SetupPiProvider`, `$SetupOmpProvider` | `resolveAgentSetupProvider(<agent>.provider)` | Original value | literal |
| pi, omp | `SETUP_PI_RETRY_ENABLED`, `SETUP_OMP_RETRY_ENABLED` | `$SetupPiRetryEnabled`, `$SetupOmpRetryEnabled` | `<agent>.retry.enabled` | Empty for null, otherwise `true` or `false` | `$null` for null, otherwise bool |
| pi, omp | `SETUP_PI_MAX_RETRIES`, `SETUP_OMP_MAX_RETRIES` | `$SetupPiMaxRetries`, `$SetupOmpMaxRetries` | `<agent>.retry.maxRetries` | optional number | optional number |
| pi | `SETUP_PI_THINKING_LEVEL` | `$SetupPiThinkingLevel` | `pi.thinkingLevel` | optional | optional |

A value containing NUL fails the entire render without partial output.

## 6. token.ts

| Symbol | Value or behavior |
|---|---|
| `AGENT_SETUP_TOKEN_LENGTH` | 43 |
| `AGENT_SETUP_TOKEN_PREFIX_PATTERN` | `[A-Za-z0-9_-]{43}.*` constrains route parameters and matches the entire path segment. `.` excludes LF, CR, U+2028, and U+2029 |
| `generateAgentSetupToken()` | Unpadded base64url text of 32 CSPRNG bytes, always 43 characters |

## 7. wire.ts

All three schemas are ordinary objects that strip unknown keys. Validation follows table order.

| Schema | Fields |
|---|---|
| `agentSetupCreateBody` | `apiKeyId` is a string of at least one character |
| `agentSetupUpdateBody` | `token` is a string of at least one character, `configuration` uses `agentSetupConfigurationSchema`, and `expectedRevision` is a nonnegative safe integer |
| `agentSetupHeartbeatBody` | `token` is a string of at least one character |

`token` has no further length or character set checks.

## 8. routes.ts

### Constants

| Symbol | Value |
|---|---|
| `SETUP_LEASE_TTL_MS` | 300000 |
| `SETUP_TOKEN_MAX_ATTEMPTS` | 5 |
| `NON_CACHEABLE_HEADERS` | `cache-control: no-store`, `pragma: no-cache`, `expires: 0`, `referrer-policy: no-referrer`, `x-content-type-options: nosniff` |
| `SCRIPT_RESPONSE_HEADERS` | `NON_CACHEABLE_HEADERS` plus `content-type: text/plain; charset=utf-8` |

### Internal functions

- `withFreshToken(insert)` calls `insert` with a new token. If it throws `AgentSetupTokenCollisionError` before the fifth attempt, retry with another fresh token. Propagate a fifth collision or any other error unchanged.
- `parseConfiguration(record)` parses `configurationJson` using `JSON.parse`, validates with `agentSetupConfigurationSchema`, and returns the output. Failures throw `SyntaxError` or `ZodError`.
- `leaseProjection(record, publicScriptBasePath)` returns the fields starting at token in the table below, in table order. The caller prepends status.
- `restorableConfiguration(record, selectableKeyIds)` parses the configuration and returns it if `apiKeyId` is listed, otherwise null.
- `resolveServeableLease(deps, token)` performs these steps in order, returning null on any unmet condition. `findByToken` must return a record whose `expiresAt` exceeds the current time (equality counts as expired). Check `userExists(record.userId)`, parse the configuration, then require a non-null result from `resolveApiKey(record.userId, configuration.apiKeyId)`. Success returns `{apiKey: secret, apiKeyName: name, configuration}`. Configuration parsing errors propagate.
- `publicErrorDiagnostics(error, token)` returns `Thrown value type: <typeof>` for non-Error values. For an Error, return `<name>`, LF, and stack frame text beginning at the first stack line matching `^\s*at\s`, or `(stack unavailable)` if none matches. Replace every token occurrence in the frames with `[setup-token]`. Omit the error message.

Lease response fields follow.

| Key | Value |
|---|---|
| `status` | `ok` or `revision-conflict` |
| `token` | Record token |
| `configuration` | Parsed configuration in schema key order |
| `configurationRevision`, `expiresAt` | Same-named record fields |
| `scripts` | `claude`, `codex`, `omp`, `pi` in that order, each with shape `{sh, ps1}` and values of the form `<publicScriptBasePath>/<token>/<agent>.<sh or ps1>` |

Tokens in `scripts` are not URL-encoded.

### `createAgentSetupPublicRoutes(deps)`

`AgentSetupPublicDeps` has the following fields.

| Field | Description |
|---|---|
| `repository.findByToken(token)` | Return a record or null |
| `userExists(userId)` | |
| `resolveApiKey(userId, apiKeyId)` | `{name, secret}` or null. Return null for missing keys and keys belonging to another user |

Register specific files in order claude, codex, pi, omp, with sh followed by ps1 for each agent and js immediately afterward for pi and omp. All specific files match before either fallback route.

| Method | Path | Handling |
|---|---|---|
| GET, HEAD | `/:token/{claude,codex,pi,omp}.{sh,ps1}` | Script |
| GET, HEAD | `/:token/{pi,omp}.js` | extension |
| Any | `/:token` with token matching `AGENT_SETUP_TOKEN_PREFIX_PATTERN` | 404 |
| Any | The preceding token segment and any path beneath it, including trailing `/` | 404 |

In the first two rows, `:token` is any single nonempty path segment without a length check. The last two rows cover only segments starting with 43 base64url characters. Unmatched requests such as `/api/setup/short/other.txt` pass to subsequent middleware and routes. Filenames are case-sensitive.

Paths match decoded text under the shared rules in [gateway-control-plane.md](gateway-control-plane.md). Thus `pi%2Esh` equals `pi.sh`, `%61` in a token equals `a`, and `%2F` stays within the same segment. The `token` parameter undergoes another `decodeURIComponent` pass, preserving malformed escape sequences verbatim.

The script handler proceeds as follows.

1. If `resolveServeableLease` returns null, respond with 404, an empty body, and `SCRIPT_RESPONSE_HEADERS`.
2. For HEAD, return 200 with an empty body and `SCRIPT_RESPONSE_HEADERS` without rendering the script.
3. Append `SETUP_SCRIPT_BODIES[agent][language]` to the rendered prefix and return 200 with `SCRIPT_RESPONSE_HEADERS`.
4. On any exception return 500, `{"error":{"type":"internal_error"}}`, `content-type: application/json`, and `NON_CACHEABLE_HEADERS`. HEAD has an empty body. Also write one stderr entry with two arguments joined by one space, `Agent Setup: failed to serve a public setup script` and the result of `publicErrorDiagnostics`.

For `pi` and `omp`, derive `extensionPath` from the request path by replacing the final `/<agent>.<sh or ps1>` with `/<agent>.js`. The request path includes the mount prefix, excludes the query, and uses `decodeURI` decoding while preserving `%25`. Thus `/api/setup/a%20b'c%25d/pi.sh` yields `/api/setup/a b'c%25d/pi.js`.

The extension handler follows the same first two steps, then returns 200 with `SCRIPT_RESPONSE_HEADERS` and `SETUP_NODE_PI_EXTENSION` or `SETUP_NODE_OMP_EXTENSION` without rendering. A NUL in the key has no effect. Exception handling is identical except that the first log argument is `Agent Setup: failed to serve the <agent> extension`.

Unknown tokens, expiration, deleted users, and unavailable keys all produce identical 404 responses. Responses omit ETag and ignore Range and conditional requests.

### `createAgentSetupControlRoutes(deps)`

`AgentSetupControlDeps` has the following fields.

| Field | Description |
|---|---|
| `repository` | Full `AgentSetupRepository` |
| `publicScriptBasePath` | Public script mount path without trailing `/` |
| `getUserId(c)` | Authenticated user id |
| `listSelectableApiKeyIds(userId)` | Selectable key ids in priority order |

Body validation runs first via `@hono/zod-validator`. Schema failure returns 400 with `{"success":false,"error":{"name":"ZodError","message":<indented JSON for issues>}}`. Invalid or empty JSON throws `HTTPException(400, "Malformed JSON in request body")`. Non-JSON content types validate as `{}`. See [zod-behavior.md](zod-behavior.md#failure-responses). All responses use compact JSON with `content-type: application/json`.

`POST /` uses body schema `agentSetupCreateBody`.

1. An empty selectable key list returns 409 `{"status":"no-selectable-key"}` after body validation and before list membership checks.
2. An unlisted `apiKeyId` returns 400 `{"error":"The selected API key is not available on your account."}`.
3. Read `latestByUserId`, including expired records. If a record exists and `restorableConfiguration` is non-null, reuse its configuration with `apiKeyId` replaced by the request value. Otherwise use `defaultAgentSetupConfiguration(apiKeyId)`. Stored configuration parsing errors propagate.
4. Read the current time once. Use `withFreshToken` to call `insertForUser` with `expiresAt` set to the current time plus TTL and `configurationJson` set to compact configuration JSON. Retries reuse the same time.
5. Return 200 with a lease response whose `status` is `ok`.

`PUT /` uses body schema `agentSetupUpdateBody`.

1. If `configuration.apiKeyId` is absent from the selectable list, including an empty list, return 400 with the same message as above.
2. Call `updateConfiguration({userId, token, expectedRevision, configurationJson, now, expiresAt: now + TTL})`.
3. For `ok`, return 200 with the new record's lease response. For `revision-conflict`, return 409 with the current record's lease response and `status` set to `revision-conflict`. For `missing`, return 409 `{"status":"missing"}`.

`POST /heartbeat` uses body schema `agentSetupHeartbeatBody` and calls `renewLease({userId, token, expiresAt: current time + TTL})`. For `ok` return 200 with the lease response. For `missing` return 409 `{"status":"missing"}`. Skip selectable key checks. Expired records still present can be renewed.

Tokens belonging to another user yield `missing`. The mounting application's `onError` handles exceptions.

## 9. Installer and server contract

Script bodies are static data. The server renders only the prefix described above. The following conventions apply to joint debugging and end-to-end checks.

| Item | Contract |
|---|---|
| Gateway address | Bash reads `SETUP_ENDPOINT` and PowerShell reads `$SetupEndpoint`. The party running the command sets the value, which must begin with `http://` or `https://`. The prefix omits this value |
| Extension download | Strip trailing `/` from the gateway address, append `SETUP_EXTENSION_PATH`, and issue GET |
| Model discovery | Both extensions request `<endpoint>/v1/models?endpoint=<encoded endpoint>&provider=<encoded provider>` with `Authorization: Bearer <key>` and the agent's own User-Agent. The data plane models route defines the response format |
| Language versions | Bash 3.2 or later, Windows PowerShell and PowerShell 7 |
