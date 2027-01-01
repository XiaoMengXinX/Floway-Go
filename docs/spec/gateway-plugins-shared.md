# Plugin manifest and host contract

These rules apply to the epoch 2 Plugin SDK pinned in [web/release.json](../../web/release.json). The [archive manager](gateway-plugins-manager.md) handles installation and stored reports. The [host](gateway-plugins-host.md) provides runtime imports.

## Manifest

The archive extension is `.flwplg`. Check an explicitly supplied `schemaVersion` before parsing the rest of the manifest. Only the number 2 is supported. A missing version goes through normal field validation. A positive integer `hostCompat.hostContractEpoch` is structurally valid. Compatibility checks compare it with host epoch 2 separately on each provided side.

The strict manifest schema emits keys in this order.

```text
schemaVersion id name version description author homepage contributions internalHostModules hostCompat server web
```

The plugin id matches `^[a-z0-9][a-z0-9._-]{0,63}$`. The version is a nonempty string. The optional author is a string and the optional homepage is a web URL. At least one entry is required. Server and web entries each have an archive-relative POSIX path in `entry`. Web entries can also have a list of style paths and a locale-to-path map. Collect web assets in entry, styles, locales order and keep the first occurrence of each path. The server entry cannot also be a web asset.

### Localized text

The name, optional description, upstream display names and optional panel title accept a nonempty string or a map containing a lowercase `en` entry. Trim every string before checking for empty values. Keep locale key order. Keys match `^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$` and must be unique ignoring case. Check individual entries before reporting a missing or empty English entry.

Resolve a language by replacing underscores with hyphens and trying successively shorter prefixes, ignoring case. Chinese falls back to `zh-Hans`. English is the final fallback. Stored plugin names and report names use English. The manifest preserves the localized value.

### Contributions

The required `contributions` object can be empty. All contribution objects are strict. A namespaced id has the form `<pluginId>:<slug>` where the slug matches `^[a-z0-9][a-z0-9-]*$`. The prefix must equal the declaring plugin id.

| Field | Shape and rules | Entry |
|---|---|---|
| upstreams | Array of unique kinds with a displayName. A kind uses the plugin namespace unless overridesBuiltin is true, in which case it must be a bare slug. Activation checks the built-in registry. | Either |
| customModelMetadata | Empty object | Server |
| modelsCatalog | At least one of transforms or formatters. Each supplied array is nonempty and contains namespaced ids with optional integer order. Ids are unique within each array. | Server |
| pipelineStages | Nonempty array with unique namespaced ids, anchor, optional routes and optional integer order. Routes, if supplied, form a nonempty list of unique route keys. | Server |
| scheduledJobs | Nonempty array of unique namespaced ids with positive safe integer intervalMs | Server |
| controlRoutes | auth defaults to admin and also accepts authenticated | Server |
| panel | Optional localized title | Web |

[The contribution schemas](../../internal/gateway/plugins/shared/contributions.go) define the ordered route keys and anchors. Field validation runs before duplicate checks for upstream kinds, stage ids and job ids. Cross-field validation checks catalog, control route and panel entry requirements, upstream ownership, transform and formatter ownership, metadata entry, stage entry and ownership, then job entry and ownership. Finally check for a missing entry and overlapping paths.

## Host compatibility

Both compatibility evaluation and the server fingerprint take the manifest fields `hostCompat` and `internalHostModules`. The latter is an optional strict object with optional server and web lists of unique nonempty strings. The SDK checks the list against imports at build time. The manifest parser accepts unknown specifiers.

The [server and web specifier lists](../../internal/gateway/plugins/shared/specifiers.go) define runtime imports. Only the server modules `@floway-dev/gateway-repo`, `@floway-dev/gateway-runtime`, `@floway-dev/http` and `@floway-dev/platform` are internal. The [host table](../../internal/gateway/plugins/shared/host-compat.json) also contains contract types selected by [side and contribution](../../internal/gateway/plugins/shared/contracts.go). The models-catalog, gateway-plugins-shared and upstream-custom-shared packages in the table supply types only.

For a host table refresh, retain runtime exports, namespace hashes, synthetic defaults and the declared contract types from the SDK metadata. At this revision the host has 46 packages and 1,418 symbols. Sorting package and symbol names by UTF-16 code units and serializing the epoch and packages as compact JSON yields SHA-256 `69263c7c70aad8dad5405920990633fdffea3cac905670983dc814ffff356556`.

Emit an epoch mismatch first. Visit required packages in manifest order. A missing package produces one error and ends processing for that package. An undeclared internal module produces `UNDECLARED_INTERNAL_HOST_MODULE` even with an empty symbol map. Continue checking symbols in manifest order. Missing symbols are errors and signature changes are warnings.

The server fingerprint starts with `epoch:<host epoch>`. Sort required packages and their symbols by UTF-16 code units. Before each package's symbol lines, append a line of the form `level:<length>:<specifier>\0<level>` with a NUL separator and UTF-16 length. The level is `standard`, `internal:declared` or `internal:undeclared`. The [fingerprint implementation](../../internal/gateway/plugins/shared/compat.go) describes the symbol encoding and FNV passes. [Reference cases](../../internal/gateway/plugins/shared/testdata/vectors/epoch2.json) cover issue order, localized values, diagnostics and fingerprints.
