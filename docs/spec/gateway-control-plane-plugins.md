# gateway/control-plane: plugins/routes.ts

This specification covers HTTP routes for plugin management, plugin web assets and Plugin SDK downloads. In `gateway/plugins`, `PluginManager` validates, installs and runs plugins. See [gateway-control-plane.md](gateway-control-plane.md) for common rules.

Dependencies include `PluginManager` (`getWebRuntimeResponse`, `readWebAsset`, `listReports`, `readArchive`, `validateArchive`, `installOrUpdate`, `setEnabled`, `uninstall`), `PluginOperationError`, `isValidPluginSdkTarballFilename` (`/^floway-plugin-sdk-[a-z0-9-]+-[0-9a-f]{8}\.tgz$/`), `parsePluginSdkMeta` and `sha256Hex`.

The vectors use a test double for the plugin manager. The `plugins` field supplies method return values and `trace` records calls. The `getWebRuntimeResponse` double gives each item in the `plugins` array an `entryUrl` property with the value `buildPluginWebAssetUrl(id, sha256, entry)`.

## 1. Constants and helpers

| Symbol | Description |
|---|---|
| `PLUGINS_API_BASE_PATH` | `/api/plugins` |
| `PLUGIN_OP_ERROR_STATUS` | `invalid-archive` 400, `not-found` 404, `conflict` 409 |
| `updatePluginBody` | strict, `{enabled: boolean}` |
| `adminDirectAuthMiddleware` | Non-admins receive 403 `Admin privileges required`. API key authentication yields 403 `Direct admin authentication (session or x-floway-admin-key) is required` |
| `readUploadedPluginBytes(c)` | Reads the entire body and returns `{ok: true, bytes: Uint8Array}`. An empty body yields `{ok: false, error: "Plugin archive body is empty"}` and the caller returns 400. No content type check or size limit applies |
| `toResponseBody(bytes)` | For an ArrayBuffer, returns a new view with the same offset and length sharing the original storage. For a SharedArrayBuffer, copies the active range into a separate buffer |

`handlePluginOp(c, fn)` maps `PluginOperationError` to `{error: message, inUse?, diagnostics?}` with the corresponding status. It emits the last two fields only when present, including empty arrays. Other errors propagate as 500. Only validate, installOrUpdate, setEnabled and uninstall use this wrapper. GET reads pass `PluginOperationError` directly to the common 500 handler. See `readFailures.json`.

`contentTypeForAssetPath(path)` uses the first matching suffix after lowercasing.

| Suffix | Content type |
|---|---|
| `.mjs`, `.js` | `text/javascript; charset=utf-8` |
| `.css` | `text/css; charset=utf-8` |
| `.json` | `application/json; charset=utf-8` |
| `.svg` | `image/svg+xml` |
| `.png` | `image/png` |
| `.webp` | `image/webp` |
| `.woff2` | `font/woff2` |
| Other | `application/octet-stream` |

`buildPluginWebAssetUrl(id, sha256, path)` produces `/api/plugins/<id>/<sha256>/assets/<path>`, applying `encodeURIComponent` to the id, the sha256 and each path segment individually.

`parsePluginWebAssetPath(fullPath, id, sha256)` extracts the asset path from the undecoded pathname and returns null on invalid input.

1. The pathname must start with the URL prefix above, rebuilt by re-encoding the decoded id and sha256. This requires canonical encoding of the request id. Neither `p%2Ex` nor lowercase `%c3%bc` matches.
2. The remainder must be nonempty. Split it on `/`. Each segment must be nonempty, decodable by `decodeURIComponent` and free of `/` after decoding.
3. Return the decoded segments joined with `/`. Preserve backslashes for the plugin manager to evaluate.

`etagMatches(ifNoneMatch, etag)` returns false if the header is absent. Split on `,` and trim each item. An item matches if it is `*` or equals the etag after stripping one leading `W/` from both values. Unquoted values do not match.

## 2. createPluginSdkRoutes

Mounted publicly at `/api/plugins/sdk`. Assets come from `pluginSdkAssets.readAsset(path)`. Missing configuration and a null result both count as a missing asset.

| Route | Missing | Success |
|---|---|---|
| `GET /meta.json` | 404 `Plugin SDK is not available in this deployment.` | JSON parsed by `parsePluginSdkMeta` with keys in schema order |
| `GET /skill.md` | 404 `Plugin SDK skill guide is not available in this deployment.` | Raw bytes, `content-type: text/markdown; charset=utf-8` |
| `GET /tarballs/:filename` | 404 `Plugin SDK tarball not found.` | Raw bytes as described below |

The first two routes set `etag` to the double-quoted lowercase hex SHA-256 digest of the raw bytes and send `cache-control: no-cache` and `x-content-type-options: nosniff`. A matching `if-none-match` yields 304 with the same three headers, no body and no `content-type`. The handler parses `meta.json` before checking the ETag. Invalid content yields 500. The ETag covers the original file bytes, which may differ from the response text.

For `tarballs`, an invalid filename yields 400 `Invalid plugin SDK tarball filename.` without reading the asset. Successful responses include `content-type: application/gzip`, `content-disposition: attachment; filename="<filename>"`, `cache-control: public, max-age=31536000, immutable` and `x-content-type-options: nosniff`.

Other paths under `/api/plugins/sdk` fall through to authentication.

## 3. createPluginRoutes

`createPluginRoutes(pluginManager)` returns a subapp mounted at `/api/plugins`. The root `/` below resolves to `/api/plugins` after mounting. Routes appear in registration order.

| Route | Access | Behavior |
|---|---|---|
| `GET /web-runtime` | Signed in | JSON from `getWebRuntimeResponse(repo, buildPluginWebAssetUrl)` |
| `GET /:id/:sha256/assets/*` | Signed in | An invalid path or a null result from `readWebAsset` yields 404 `Plugin asset not found`. Success sets `content-type` per the table above, `cache-control: private, max-age=31536000, immutable` and `x-content-type-options: nosniff` |
| `GET /` | Direct admin | `{"plugins": listReports()}` |
| `GET /:id/archive` | Direct admin | A null result yields 404 `Plugin "<id>" archive not found.`. Success sets `content-type: application/octet-stream`, `content-disposition: attachment; filename="<filename>"`, `cache-control: private, no-store` and `x-content-type-options: nosniff` |
| `POST /validate` | Direct admin | The body contains archive bytes. Returns the result of `validateArchive` without installing |
| `POST /` | Direct admin | Calls `installOrUpdate` and returns its `report` with 201 if `created` is true, otherwise 200 |
| `PATCH /:id` | Direct admin | Validates with `updatePluginBody` and returns the result of `setEnabled(id, enabled)` |
| `DELETE /:id` | Direct admin | Calls `uninstall(id)` and returns `{"ok":true}` |

“Direct admin” means `adminDirectAuthMiddleware` runs before body reading and validation.
