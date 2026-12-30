# gateway/control-plane: Settings and model aliases

See [gateway-control-plane.md](gateway-control-plane.md) for common rules, [gateway-control-plane-schemas.md](gateway-control-plane-schemas.md) for schemas and [gateway-repo-accounts.md](gateway-repo-accounts.md) for storage.

Dependencies include `gateway/repo` (`clientSettings`, `siteSettings`, `singleSignOn`, `modelAliases`), `gateway/web-search` (`loadWebSearchConfig`, `saveWebSearchConfig`, `parseWebSearchConfigStrict`, `testWebSearchConfigConnection`), `gateway/runtime` (`shortId`) and `controlplane/shared` (`nextSortOrder`).

## client-settings/routes.ts

| route | Behavior |
|---|---|
| `GET /api/client-settings`, `getClientSettings` | `{global, user}` contains each layer’s overrides, with `{}` for an unset layer. Excludes the key layer and does not compute effective values |
| `PUT /api/client-settings/global`, `putGlobalClientSettings` | Admin only. Replaces the entire global layer with the body and returns `{"global": normalized body}` |
| `PUT /api/users/me/client-settings`, `putOwnClientSettings` | API key authentication yields 401 `Client settings require a signed-in dashboard session or admin key`. Replaces the caller’s entire user layer with the body and returns `{"user": …}` |

If normalization leaves no keys, delete the row and return `{"global":{}}` or `{"user":{}}` respectively. GET reads the global and current user rows in parallel. An admin’s API key can modify the global layer.

## site-settings/routes.ts

| route | Behavior |
|---|---|
| `GET /api/bootstrap` | Public. Read site and single sign-on settings concurrently. Return stored `site_name` (null selects built-in branding), stored `public_origin`, `runtime` from `getRuntimeInfo`, `passkey` and `single_sign_on`. Offer `{rpId}` only for a [ready origin](gateway-contracts.md#passkeys). Independently offer `{providerName, startUrl}` only when SSO is enabled and the site origin is non-null. Append `/auth/oidc/start` directly to that origin. Each unavailable offer is null. Node returns `{"kind":"node","runtimeLocation":"LOCAL"}` by default and uppercases a nonempty `RUNTIME_LOCATION`. The next request reflects saved settings |
| `GET /api/site-settings`, `getSiteSettings` | Admin only. Return `site_name`, `public_origin`, `offload_large_request_fields` (nullable stored overrides), then `offload_large_request_fields_default` computed independently for the current runtime (true only on Cloudflare) |
| `PUT /api/site-settings`, `putSiteSettings` | Admin only. Save the normalized overrides and return the same shape as GET without reloading. Omitting `site_name` clears it. Require [`public_origin`](gateway-control-plane-schemas.md#site-settings-import-and-export) and a boolean or null for `offload_large_request_fields`. Only a null normalized origin triggers an SSO lookup. If enabled, return 400 `Cannot clear External URL while single sign-on is enabled.` |

## search-config/routes.ts

| route | Behavior |
|---|---|
| `GET /api/search-config`, `getWebSearchConfigRoute` | `loadWebSearchConfig()` includes the plaintext API key. Invalid stored values yield 500 |
| `PUT /api/search-config`, `putWebSearchConfigRoute` | `saveWebSearchConfig(body)` returns the saved value with all strings trimmed. Does not check whether the passthrough upstream or model exists |
| `POST /api/search-config/test`, `testWebSearchConfigRoute` | Runs one live search with the configuration in the body without saving it. Returns the result of `testWebSearchConfigConnection` with 200 if `ok` is true, otherwise 400 |

On test failure the body is the function’s result object. Its `error` field holds an object of the form `{code, message}` instead of a string.

## model-aliases

Both functions in `model-aliases/serialize.ts` return new objects while retaining the input references for `targets` and `announced_metadata`. See `wire.json` for ordinary function vectors.

- `recordToWire(record)` returns the keys `id`, `name`, `kind`, `selection`, `display_name`, `visible_in_models_list`, `targets`, `announced_metadata`, `sort_order`, `created_at` and `updated_at`.
- `wireToRecord(wire, {id, sortOrder, createdAt, updatedAt})` reverses the mapping, taking these four fields exclusively from the second argument. When constructing that argument, the route gives precedence to `sort_order` in the body.

### model-aliases/routes.ts

`isAliasNameCollision(error)` requires an Error whose message contains `UNIQUE constraint failed: model_aliases.name`.

| route | Behavior |
|---|---|
| `GET /api/aliases`, `listAliases` | Array ordered by `sort_order, created_at` |
| `POST /api/aliases`, `createAlias` | Reads all aliases even when a sort order is supplied, then uses the current time for both timestamps. Sets `id` to `shortId("alias")`. The default for `sort_order` is `nextSortOrder(existingAliases)`. Returns 201 |
| `PUT /api/aliases/:id`, `updateAlias` | A missing alias yields 404 `Alias not found`. Replaces the entire alias, retaining `sort_order` by default and always preserving `created_at` |
| `DELETE /api/aliases/:id`, `deleteAlias` | Always returns 204 with no body, even if absent |

A name already in use on creation or update yields 409 `Alias <name> already exists`. Names are case-sensitive and may contain `/`, so routes address aliases by `id`. Neither target existence nor name collisions with real models are checked. If the alias is deleted during an update, the repository throws `alias <id> not found`, resulting in 500.

The response is built from the request without rereading the database. Both `targets` and `announced_metadata` retain the schema output key order.
