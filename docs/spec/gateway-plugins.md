# gateway/plugins — Plugin packages and shared rules

A plugin is a ZIP package uploaded by an administrator. It contains a manifest and precompiled JavaScript entries. The gateway runs the server entry, which registers contributions through six drivers. The dashboard runs the web entry. The gateway only validates and serves the static files for that entry.

| Specification | Coverage |
|---|---|
| This document | Terminology, package format, manifest, compatibility data, diagnostics and status |
| [Shared contract](gateway-plugins-shared.md) | Localized text, contributions, ownership and module levels |
| [gateway-plugins-manager.md](gateway-plugins-manager.md) | Archive validation, `PluginManager`, storage, reports, and the web asset cache (all symbols in `runtime`) |
| [gateway-plugins-host.md](gateway-plugins-host.md) | Code loading, available globals, host modules, and every export |
| [gateway-plugins-extension.md](gateway-plugins-extension.md) | What plugins can register and the invocation contract |
| [gateway-app.md](gateway-app.md) | Built-in registries, driver order, and `createApp` |

See [gateway-control-plane-plugins.md](gateway-control-plane-plugins.md) for the HTTP layer, the `gateway/repo` specification for database tables, and [gateway-runtime.md](gateway-runtime.md) for process startup order.

Dependencies include `zod` (see [zod-behavior.md](zod-behavior.md) for error text and issue rules) and the text semantics of `JSON.parse` and `JSON.stringify` (`jsonx`).

JavaScript platform behavior determines ordering and length. `Object.keys` lists canonical decimal array index keys from 0 through 4294967294 in ascending order, followed by other string keys in insertion order. By default, `Array.prototype.sort()` compares UTF-16 code units. Both `string.length` and `charCodeAt` operate on UTF-16 code units.

## Vectors

`internal/gateway/plugins/shared/testdata/vectors/<symbol>.json` uses the common format in `docs/spec/README.md` with the following conventions.

| File | Convention |
|---|---|
| `constants.json` | One case. `result` contains the constant values, with patterns represented by source |
| `pluginManifestSchema.json`, `pluginArchivePathSchema.json` | `result` contains the `safeParse` result, either `{success: true, data}` or `{success: false, issues, errorMessage}`. Successful manifest cases also include json, the JSON.stringify text in output key order |
| `createHostImport.json` | The host is `{m: {x, f}}`, `args` is the specifier, and `result` lists the keys of the retrieved module |
| `instantiatePluginFactory.json` | `args[0].$js` is a JavaScript expression that evaluates to `mod`. The side is server, the id is acme.demo, and the host provides m.x=1. The result includes typeof setup and may include seen (the factory's observations) and receiver (whether setup returns its own module) |
| `freezeHostModules.json` | One case recording frozen state and reference relationships |

`internal/gateway/plugins/testdata/plugins/` contains sample plugin packages. Scenario files reside in `internal/gateway/plugins/testdata/vectors/`. See [gateway-plugins-extension.md](gateway-plugins-extension.md) for the format.

## 1. Overall flow

1. The author uses the SDK to bundle TypeScript source into a single `.flwplg` file.
2. An administrator uploads the file. The server unpacks it, audits the manifest, entries, and locales, and checks how an update would affect existing resources.
3. Installation writes to the file store and the `plugins` table first, then evaluates host compatibility and updates the evaluation results. The loader instantiates runnable server entries. The manager waits for `setup(ctx)` to finish before processing registrations.
4. Node loads all enabled plugins before listening. In lazy mode, installation runs a preflight check and leases trigger activation on demand.

An unsupported schema with a recoverable identity installs as archive-incompatible with a null manifest and the original manifest text. With schema 2, an epoch mismatch instead leaves the manifest intact and marks each supplied side incompatible, reporting web before server. Neither case runs setup. Upload preflight, installation and startup loading use separate setup sessions. See the manager specification for the exact order of side effects.

## 2. Package format

The ZIP archive has the `.flwplg` extension and must contain `manifest.json` at its root. The table shows the SDK output layout. The gateway looks up files by manifest path and accepts other names.

| path | Contents |
|---|---|
| `manifest.json` | JSON with two-space indentation and one trailing newline |
| `server/index.mjs` | Server entry |
| `web/index.mjs` | web entry |
| `web/style.css` | Generated CSS, present when nonempty |
| `web/locales/<lang>.json` | Translations |

Files omitted from the manifest must also pass path validation and remain in the unpacked Map.

Each bundled server or web entry is an ES module that meets these requirements.

- It contains no `import`, `export … from`, or dynamic `import()`.
- It contains no top-level await.
- It uses `export default` to export a synchronous function that takes the host import function and returns an object with `setup(ctx)`.

The factory takes `HostImportFn` as its sole argument. See the [registration lifecycle](gateway-plugins-extension.md#registration-lifecycle) for setup methods.

The SDK targets ES2022 without minification and replaces `process.env.NODE_ENV` with `"production"` at build time. It bundles private npm dependencies into the entry and leaves host modules as `__flowayImport` calls. Source entries must export a named `setup` function. The SDK generates the default factory, writes schema version 2 and epoch 2, and records imported host symbols plus the [contract types for each side and contribution](../../internal/gateway/plugins/shared/contracts.go) in `hostCompat`. Internal module declarations must match compiled imports on that side. The SDK rejects unknown, standard or unused declarations, undeclared internal imports and declarations for absent entries. The initializer prefixes a bare `--kind` slug with the plugin id and rejects a foreign namespace. Built-in packages use bare kinds with `overridesBuiltin:true`. Handwritten archives may use newer syntax. The auditor accepts all syntax that acorn 8.19.2 accepts with `ecmaVersion: "latest"`.

### archive-path.ts

#### isValidPluginArchivePath(value: string) → boolean

Returns false for an empty string, a leading or trailing `/`, any `\`, any character from U+0000 through U+001F or U+007F (`CONTROL_CHAR_PATTERN` is `/[\u0000-\u001f\u007f]/`), or a split on `/` that yields an empty segment, `.` or `..`. All other inputs return true, including spaces, non-ASCII characters, and `...`.

`pluginArchivePathSchema` requires a nonempty string and then applies the function above as a refinement. The two errors are `Archive path must be non-empty` and `Archive path must be a relative POSIX path without "..", leading "/", backslashes, or control characters`. An empty string produces both issues in that order.

## 3. manifest.ts

### Constants

| Symbol | Value |
|---|---|
| `PLUGIN_ARCHIVE_EXTENSION` | `.flwplg` |
| `PLUGIN_MANIFEST_SCHEMA_VERSION` | `2` |
| `HOST_CONTRACT_EPOCH` | `2` |
| `PLUGIN_ID_PATTERN` | `/^[a-z0-9][a-z0-9._-]{0,63}$/` |
| `PLUGIN_CONTRIBUTION_SLUG_PATTERN` | `/^[a-z0-9][a-z0-9-]*$/` |
| `PLUGIN_CONTRIBUTION_ID_PATTERN` | `/^(?:[a-z0-9][a-z0-9._-]{0,63}:)?[a-z0-9][a-z0-9-]*$/` |

In these patterns, `$` matches only the end of the string. `"a\n"` is invalid.

### pluginManifestSchema

The top level is a strict object. Parsed keys follow table order regardless of input order. Fields marked optional use `exactOptional`. An absent key is valid, but explicit `undefined` and `null` values are invalid.

| Key | Type | Rules and custom error text |
|---|---|---|
| `schemaVersion` | literal `2` | |
| `id` | string | `PLUGIN_ID_PATTERN`, `Plugin id must match /^[a-z0-9][a-z0-9._-]{0,63}$/` |
| `name` | localized text | Trimmed, nonempty |
| `version` | string | At least one character. No semver requirement |
| `description` | localized text, optional | Same rules as name |
| `author` | string, optional | May be empty |
| `homepage` | URL, optional | `z.url` with protocol matching `/^https?$/`. Trim first, require a `/^https?:\/\//i` prefix, and parse as a WHATWG URL. Remove all TAB, LF, and CR characters from the trimmed output, preserving case |
| `contributions` | strict object | See below |
| `internalHostModules` | strict object, optional | Optional server and web arrays of unique nonempty strings |
| `hostCompat` | strict object | See below |
| `server` | strict object, optional | `entry` uses `pluginArchivePathSchema` |
| `web` | strict object, optional | `entry`, optional `styles` array of paths, and optional `locales` record mapping nonempty string keys to paths |

See the [shared contract](gateway-plugins-shared.md) for localized fields, all seven contribution types, entry requirements and validation order. The schema accepts an empty contributions object. Only built-in overrides use bare upstream kinds.

In `hostCompat` (`pluginHostCompatSchema`), `hostContractEpoch` is a positive safe integer. Both `server` and `web` are optional and use `packageSymbolHashesSchema`, defined as `record(nonempty string, record(nonempty string, nonempty string))`. Outer keys are module specifiers, inner keys are symbol names, and values are hashes.

After contribution checks, two final refinements run in order.

1. At least one of `server` and `web` must be present or validation reports `Plugin manifest must declare at least one of server or web entry`.
2. When `server` is present, `server.entry` must not occur in `collectDeclaredWebAssetPaths` or validation reports `Server entry path must not overlap with declared web assets`. Paths are compared literally.

Issues for one manifest follow field order in the table, followed by unknown keys and finally refinements. Whether refinements run after earlier issues depends on whether those issues allow validation to continue. See zod-behavior for the rules. `pluginMetadataFields` groups the metadata and contribution fields and also serves the SDK configuration schema. `pluginServerEntrySchema` and `pluginWebEntrySchema` are the schemas for `server` and `web`.

| Function | Behavior |
|---|---|
| `parsePluginManifest(raw)` | Returns a new object on success and throws `ZodError` on failure |
| `hasUniqueKeys(items, keyOf)` | Calls keyOf once per item in order. Returns false immediately on the first duplicate in the Set, otherwise true, including for an empty array |
| `collectDeclaredWebAssetPaths(manifest)` | Returns an empty array without `web`. Otherwise lists `entry`, `styles`, and the values of `locales` (in `Object.values` order), keeping only the first occurrence of each path |
| `formatPluginArchiveFilename(id, version)` | Returns `<id>-<safeVersion>.flwplg`. Replaces each consecutive run of `[^a-zA-Z0-9._-]` in version with one `_` |
| `readUnsupportedManifestSchemaVersion(raw)` | See below |

`readUnsupportedManifestSchemaVersion` returns a string or null. If `raw` is a non-object, null, an array, or fails the `in` check for `schemaVersion` even along its prototype chain, it returns null and leaves reporting to the schema. It also returns null for a value strictly equal to `2`. Otherwise it returns `JSON.stringify(schemaVersion)`, so `"2"` yields `"\"2\""` and `null` yields `"null"`. A present key with value `undefined` produces `undefined`, which cannot occur in parsed JSON input.

## 4. Host compatibility

### HOST_COMPAT_TABLE in host-compat.generated.ts

The table has type `HostCompatTable` and shape `{hostContractEpoch: 2, packages: {<specifier>: {<symbol>: <hash>}}}`. It is functional data. The complete deployed contents reside in `internal/gateway/plugins/shared/host-compat.json`, with keys in declaration order. Plugin archives use these same hashes at build time, so Go must use this data verbatim.

`packages` includes runtime modules and type-only packages. The build tool computes each ten-character lowercase hexadecimal hash from TypeScript types.

1. For each runtime export, collect the declaration kind and the type text of the value. For classes, include construct signatures and static members. For interfaces and classes, also include members, call signatures, and index signatures.
2. Normalize local absolute paths, `node_modules` prefixes, and unique symbol numbers in the type text. Collapse whitespace to a single space.
3. Join the parts with `|` and take the first ten hexadecimal characters of SHA-256.

The symbol `*` represents the namespace hash. Sort `name=hash` pairs by export name in UTF-16 code unit order, join with newlines, and take the first ten hexadecimal characters of SHA-256. For `default`, if the module permits default imports without an explicit default export, use the first ten hexadecimal characters of the SHA-256 of `synthetic-default|<namespaceHash>`. The build tool checks that specifiers in both groups have identical runtime hashes on both sides.

The JSON table supplies the authoritative compatibility hashes. See the host specification for actual module keys.

### compat.ts

#### evaluateHostCompatSide(side, manifest, hostTable) → diagnostics

Diagnostics appear in the following order and all include `side`.

| Condition | severity | code | message |
|---|---|---|---|
| Epoch mismatch | error | `CONTRACT_EPOCH_MISMATCH` | `Plugin targets host contract epoch <plugin>, but host requires epoch <host>.` |
| Package absent from table | error | `MISSING_HOST_PACKAGE` | `Host does not expose required <side> package "<package>".` Includes `packageName` |
| Undeclared internal module | error | `UNDECLARED_INTERNAL_HOST_MODULE` | `Plugin imports internal <side> host module "<package>" without declaring it in internalHostModules.<side>.` Includes `packageName` |
| Symbol absent from package | error | `MISSING_HOST_SYMBOL` | `Host package "<package>" does not export required symbol "<symbol>".` Includes `packageName` and `symbolName` |
| Hash mismatch | warning | `HOST_SYMBOL_SIGNATURE_CHANGED` | `Host symbol "<symbol>" in "<package>" changed signature since this plugin was built.` Includes `packageName`, `symbolName`, and `detail` with value `expected <plugin hash>, host has <host hash>` |

Checks continue after an epoch mismatch. A side with no requirements checks only the epoch. Iterate over packages and symbols in `Object.entries` order. Only own properties count, so names such as `toString` and `__proto__` do not match inherited properties. Check module level even for empty symbol maps. Only a missing package skips further checks for that package. Diagnostic keys follow the order side, severity, code, optional packageName, optional symbolName, message, optional detail. The check uses the table, so even a listed specifier used exclusively on the other side counts as present regardless of the actual module.

#### computeServerCompatFingerprint(manifest, hostTable) → string

The 16 lowercase hexadecimal characters identify the host state used for a server evaluation. Host values, required names and internal module declarations contribute. The plugin's own epoch and hashes have no effect.

1. Start with `epoch:<host epoch>`.
2. Sort packages in `manifest.hostCompat.server` and their symbols by code unit. For each package append `level:<package length>:<package>\0<level>` using NUL and level `standard`, `internal:declared` or `internal:undeclared`. Then for each symbol append one item consisting of `<package length>:<package>`, NUL, `<symbol length>:<symbol>`, NUL, and `<hash length>:<hash>`. Lengths count UTF-16 code units. Use the host hash, substituting `<missing-package>` for an absent package or `<missing-symbol>` for an absent symbol.
3. For a package listing no symbols, append one item consisting of `<package length>:<package>`, NUL, `0:`, NUL, and `<length>:<present>` or `<missing-package>`.
4. Join the items with `\n` to form `input`.
5. Concatenate `fnv1a32Hex(input, 0x811c9dc5)` and `fnv1a32Hex(input + "\x00v2", 0x050c5d1f)`.

`fnv1a32Hex(input, seed)` starts with seed. For each UTF-16 code unit, XOR the low eight bits, multiply by `FNV1A_32_PRIME` (`0x01000193`), and keep the low 32 bits. For a code unit greater than `0xff`, repeat the step with the high eight bits. Zero-pad the result to eight lowercase hexadecimal characters.

### Module lists in host-import.ts

The [ordered runtime lists](../../internal/gateway/plugins/shared/specifiers.go) contain 33 server and 15 web specifiers. Both sides expose `@floway-dev/plugin-contracts`. The server also exposes `@floway-dev/gateway-data-plane/pipeline-stages`. The Dashboard supplies the web modules. See [host compatibility](gateway-plugins-shared.md#host-compatibility) for internal and type-only packages.

### host import

| Function | Behavior |
|---|---|
| `freezeHostModules(modules)` | Assign each outer Object.keys entry to a plain object. Shallow-copy each module's enumerable own properties and freeze the copy. Freeze the outer object too. Return a new object with the same export references and leave the source unchanged |
| `createHostImport(modules)` | Returns `specifier => module`. For a specifier that is not an own property, throws `Error` with the message `Disallowed host module import: "<specifier>"`. The same specifier always returns the same object. Compare specifiers literally without normalization |
| `instantiatePluginFactory(side, pluginId, mod, hostImport)` | See below |

On a frozen namespace, both `Reflect.set` for a new field and `Reflect.deleteProperty` for an existing field return `false`. Direct assignment or deletion in strict mode throws `TypeError`. Writing an ordinary inherited property counts as adding a field.

For object specifiers, the own-property check and the property read each convert the property key once. With a Symbol argument, constructing the error message throws `TypeError: Cannot convert a Symbol value to a string`. Within a realm, repeated instantiations using the same host import pass the same function reference to the factory. Separate host imports cache namespaces independently.

`instantiatePluginFactory` follows these steps.

1. If `mod?.default` is not a function, throw `Error` with the message `Plugin "<id>" <side> entry must default-export a factory function`. `mod` may be null or undefined.
2. Extract the factory function and invoke it synchronously with undefined as the receiver and `hostImport` as its only argument. Propagate any thrown value unchanged.
3. If the result is not a non-null object or `setup` is not a function, throw `Error` with the message `Plugin "<id>" <side> factory must return an object with a setup(ctx) function`. An ordinary Promise lacking setup fails. Arrays or class instances with a setup method can pass. A factory returning a function fails even if the function has a `setup` property.
4. Return the object unchanged. Later use that object as `this` when invoking `setup`. The prototype chain may supply `setup`.

## 5. Diagnostics and status in report.ts

### Data types

For `PluginDiagnosticItem`, JSON keys follow construction order. See the corresponding message descriptions and vectors for the order at each site.

| Key | Type |
|---|---|
| `side` | `server`, `web` |
| `severity` | `error`, `warning` |
| `code` | See below |
| `message` | string |
| `packageName`, `symbolName`, `detail` | string, optional |

| code | Source |
|---|---|
| `UNSUPPORTED_MANIFEST_SCHEMA` | Unsupported manifest `schemaVersion` or structure |
| `CONTRACT_EPOCH_MISMATCH`, `MISSING_HOST_PACKAGE`, `UNDECLARED_INTERNAL_HOST_MODULE`, `MISSING_HOST_SYMBOL`, `HOST_SYMBOL_SIGNATURE_CHANGED` | `evaluateHostCompatSide` |
| `DISALLOWED_IMPORT` | Entry audit |
| `LOAD_THROW` | Entry audit, missing archive, module evaluation failure, or factory failure |
| `SETUP_THROW` | Exception from `setup` or registry problem |
| `CONTRIBUTION_ACTIVATION_FAILED` | Contribution validation, compilation or commit failure |
| `WEB_RENDER_CRASH` | Dashboard only |

`PluginUsageRef` contains `contributionType`, `contributionId`, `resourceId`, and `resourceName`, all strings.

`PluginRuntimeReport` uses this JSON key order — `id`, `name`, `version`, `sha256`, `enabled`, `createdAt`, `updatedAt`, `manifest` (`PluginManifest` or null), `serverStatus`, `webStatus`, `status`, `inUse`, `diagnostics`.

`PluginWebRuntimeEntry` uses this JSON key order — `id`, `name`, `version`, `sha256`, `status` (normally the web status, incompatible for a null manifest), `serverStatus`, `contributions`, `entryUrl` (string or null), `styleUrls`, `localeUrls`, `diagnostics`. `PluginWebRuntimeResponse` has the shape `{plugins: [...]}`.

| Status | Values and meanings |
|---|---|
| `serverStatus` | `active` means loaded and registered. `standby` means available but currently unloaded. `disabled` means not enabled. `incompatible` means unmet host requirements or a failed archive audit. `failed` indicates a failure during loading, `setup`, or registration. `not-provided` means no server entry |
| `webStatus` | `compatible`, `warning` (signature change), `incompatible`, `disabled`, `not-provided` |
| `status` | See `computePluginOverallStatus` |

### Functions

`isSamePluginDiagnostic(left, right)` checks strict equality for each of the seven fields. Missing keys are equivalent to `undefined`. Extra fields do not participate.

`arePluginDiagnosticsEqual(left, right)` requires equal lengths and equal items at corresponding positions. Order matters.

`mergePluginDiagnostics(primary, secondary)` checks whether `secondary` is empty and returns `primary` itself if so. If `primary` is empty, it returns `secondary` itself. Otherwise start with a copy of `primary` and append each item from `secondary` in order only if it differs from every item already in the result. Keep existing duplicates in `primary`. Keep only the first occurrence of duplicates in `secondary` unless `primary` is empty, in which case no deduplication occurs.

`computePluginOverallStatus(enabled, serverStatus, webStatus, hasPartialContributionErrors)` applies the following rules.

1. If disabled, return `disabled`.
2. Classify each side as `not-provided` (ignored), healthy, or broken. Healthy server states are `active` and `standby`. Healthy web states are `compatible` and `warning`. All remaining states, including `disabled`, are broken.
3. With a healthy side and no broken side, if `hasPartialContributionErrors` is true return `partial`, otherwise `active`.
4. With both healthy and broken sides, return `partial`.
5. With no healthy side, including when both are `not-provided`, return `incompatible`.

## 6. Plugin SDK metadata in sdk-meta.ts

| Symbol | Behavior |
|---|---|
| `PLUGIN_SDK_TARBALL_FILENAME_PATTERN` | `/^floway-plugin-sdk-[a-z0-9-]+-[0-9a-f]{8}\.tgz$/` |
| `UNSAFE_SDK_ASSET_PATH_CHAR_PATTERN` | `/[%?#]/` |
| `isValidPluginSdkTarballFilename(filename)` | Matches the first pattern |
| `isValidPluginSdkAssetPath(relPath)` | Requires `isValidPluginArchivePath` to return true and excludes `%`, `?`, and `#` |
| `parsePluginSdkMeta(raw)` | Parses with `pluginSdkMetaSchema` and throws `ZodError` on failure |

`pluginSdkMetaSchema` is a strict object with keys in this order — `version` and `commit` (both nonempty), `sha256` (`/^[0-9a-f]{64}$/`, `SDK sha256 must be a 64-char lowercase hex digest`), `filename` (tarball pattern, `SDK filename must match floway-plugin-sdk-<commit>-<sha8>.tgz`), `hostContractEpoch` (positive safe integer), `generatedAt` (nonempty, no format check), and `sizeBytes` (positive safe integer). It does not check `filename` for consistency with `sha256` or `commit`.
