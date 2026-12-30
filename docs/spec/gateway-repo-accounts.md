# gateway/repo: Accounts, settings and administrative data

See [gateway-repo.md](gateway-repo.md) for shared conventions. Except for symbols in `plugins-sql.ts`, `scheduled-maintenance-sql.ts` and `model-alias-codecs.ts`, all symbols here are in `gateway/repo/src/sql.ts`.

## API key

Table `api_keys`. `API_KEY_COLUMNS` lists `id, user_id, name, key, server_secret, created_at, last_used_at, enabled, upstream_ids, deleted_at, dump_retention_seconds`.

| Helper | Behavior |
|---|---|
| `serializeUpstreamIds(value)` | Preserve null as SQL NULL. Write arrays with `JSON.stringify`, preserving order and duplicates. An empty array becomes `[]` |
| `sqliteBoolean(value)` | Map true to 1 and false to 0 |
| `parseUpstreamIds(raw, label)` | Return null for NULL. Invalid JSON throws `Error('upstream_ids JSON is malformed for <label>: <JSON.parse message>')`. A non-array throws `upstream_ids is not an array for <label>` (including the text `null`). Any non-string element throws `upstream_ids contains non-string entries for <label>` |
| `toApiKey(row)` | Map columns to fields. Validate `server_secret` with `parseServerSecret` using field `api_keys.server_secret for id=<id>`. If `last_used_at` is NULL, omit `lastUsedAt`. `enabled=1` maps to true. The label for `upstream_ids` is `api_keys.id=<id>` |

A single invalid row fails the entire list operation.

`SqlApiKeyRepo`

| Method | Contract |
|---|---|
| `list()` | Undeleted keys sorted by `compareApiKeysByName` from the contracts module |
| `listIncludingDeleted()` | All keys in the same order |
| `listByUserId(userId)` | The user's undeleted keys in the same order |
| `listByUserIdIncludingDeleted(userId)` | All of the user's keys in the same order |
| `findByRawKey(rawKey)` | Exact case-sensitive `key` match among undeleted keys, including keys with `enabled` set to false. Otherwise null |
| `getById(id)` | Undeleted row or null |
| `save(key)` | Upsert all fields by `id`. On conflict overwrite every column except `created_at`. Missing `lastUsedAt` sets the column to NULL. Can restore or mark a key as deleted. Duplicate `key` or `server_secret` values and malformed secrets raise constraint errors |
| `update(id, patch)` | One statement updates only fields whose values are defined. `upstreamIds: null` and `dumpRetentionSeconds: null` write NULL. Return the updated row or null for missing or deleted rows. An empty patch still returns the current row |
| `setLastUsedAt(id, t)` | Update only undeleted rows. Silently ignore misses |
| `softDelete(id)` | Set `deleted_at = now` on an undeleted row. Return whether a row matched |
| `softDeleteByUserId(userId)` | As above, returning the match count |
| `deleteAll()` | Physically delete all rows |

Changes to `dump_retention_seconds` or `deleted_at` and physical deletions trigger updates to `expiration_sweeps`.

## User

In `users`, `username` uses NOCASE collation and is unique among undeleted rows. `USER_COLUMNS` lists `id, username, email, password_hash, is_admin, created_at, deleted_at`. `toUser` maps each column directly, with `is_admin=1` mapping to true. Nullable email uses NOCASE. The partial unique index `idx_users_email_active` prevents conflicting creates and saves even under concurrent writes. Soft deletion preserves the address and releases it for reuse. Existing users start with null email. A migration creates the administrator named `admin` with id 1.

`SqlUsersRepo`

| Method | Contract |
|---|---|
| `list()`, `listIncludingDeleted()` | Undeleted users and all users, respectively, in ascending id order |
| `getById(id)` | Undeleted row or null |
| `findByUsername(name)` | Undeleted user, ASCII case-insensitive match (fold A–Z only) |
| `findByEmail(email)` | Active owner by case-insensitive email or null |
| `createNewUser(template)` | Allocate `id = max(id) + 1` in one INSERT, starting at 1 for an empty table and counting deleted ids. Return the template plus `id`. A name conflict throws `UNIQUE constraint failed: users.username`. If the insert returns no row, throw `createNewUser: insert returned no rows` |
| `save(user, groupIds?)` | Upsert by id, preserving `created_at` on conflict. If `groupIds` is supplied (even an empty array), replace the user's memberships with that set in the same atomic batch |
| `softDelete(id)` | Same as for API keys. Leave memberships, sessions, keys and external bindings intact |

## External identities

`SqlExternalIdentitiesRepo` matches exact issuer and subject strings. Return `{issuer, subject, userId, providerUsername, idTokenClaims, createdAt}` with numeric user ID and object claims. Parse stored claims without checking their contents against the binding. Syntax errors throw `id_token_claims_json is malformed for (ISSUER, SUBJECT)` with the parse error as cause. Null, scalar or array throws `id_token_claims_json must be a JSON object for (ISSUER, SUBJECT)`. Substitute the raw keys.

- `listAll()` includes deleted and orphaned owners in ascending user ID order. Bad claims fail the entire read. `find(issuer, subject)` and `getByUserId(userId)` return a binding or null regardless of user status.
- `listRemovedUsers()` joins users with non-null deletion time and returns `{id, username, email, providerUsername, deletedAt}` in ascending ID order. Email may be null. Skip claims parsing.
- `updateSnapshot(issuer, subject, providerUsername, idTokenClaims)` updates only the provider username and JSON-stringified claims. Return void even on a miss.
- `releaseRemoved(userId)` deletes the binding only when there is no active owner, including orphaned bindings. Return true for positive changes, false for zero. Undefined changes throws `SQLite driver omitted meta.changes for externalIdentities.releaseRemoved`.

### provisionUser

`ExternalUserProvision` supplies `issuer, subject, providerUsername, idTokenClaims, username, email, defaultKey, groupIds, createdAt`. Email is nullable. Require atomic batch support or throw `externalIdentities.provisionUser requires atomic SQL batch support`.

In one batch insert an active non-admin with null password hash and ID one above the maximum including deleted rows (1 if empty). Resolve the active username to insert the binding with JSON-stringified claims. Resolve issuer and subject to insert one enabled key from `{id, name, key, serverSecret}` and one membership per group ID in order, including duplicates. Missing or deleted groups resolve to NULL in a required column. Empty groups pass. Use the supplied creation time throughout. Return `created` on success.

Roll back on failure. Only classify Error messages containing the whole phrase `constraint failed` at word boundaries. Match case-insensitively in order.

1. `external_identities.issuer` followed by a comma, optional whitespace and `external_identities.subject` gives `identity-exists`.
2. `group_members.group_id` gives `group-missing`, including duplicate memberships.
3. For `idx_users_username_active`, `idx_users_email_active`, `users.username` or `users.email`, recheck the binding after rollback. Any match gives `identity-exists`, including deleted owners. Then check active groups in order. The first miss gives `group-missing`. Otherwise return `email-taken` if the message contains `email`, else `username-taken`. SQLite determines which simultaneous collision surfaces.
4. Propagate all other failures unchanged, including key conflicts and isolated `external_identities.user_id` violations. Key insertion can fail before group checks.

### restoreUsers

`SqlRepo.restoreUsers` takes `UsersRestoreInput` with `mode` (merge or replace) and required arrays `users`, `externalIdentities` and `passkeys`. Require one atomic batch even for empty merge or throw `restoreUsers requires atomic SQL batch support`. Replace first clears passkey challenges, passkeys, sessions, bindings and users in that order. Merge keeps existing rows. API keys and memberships are outside this operation.

Upsert users in input order keyed by ID, replacing username, email, password hash, admin flag and deletion time on conflict. Then upsert bindings in input order by issuer and subject. Same-owner conflicts refresh only provider username and serialized claims. Both upserts preserve existing creation times. A different owner forces a NOT NULL violation on `user_id`. A second binding for one user violates uniqueness. New bindings can reference absent owners.

Finally upsert passkeys in input order by credential ID. For the same owner replace every field including creation time, counter and last use. A different owner forces a NOT NULL violation on `passkeys.user_id`, including conflicts within the batch. Replace can reassign a previously cleared ID. Propagate failures and roll back the entire batch including deletes. Success returns void.

## Passkeys

Store transports as compact JSON preserving order, duplicates and empty strings. Write `backedUp` as 1 or 0 and read only 1 as true. Decode transports for every full row. Syntax errors throw `passkeys.transports_json is malformed for <id>` with the parse error as cause. Other shapes throw `passkeys.transports_json must be a JSON array of strings for <id>`. One invalid row fails the entire list.

| Method | Contract |
|---|---|
| `listAll()` | Order by user ID, creation time and credential ID ascending, with SQLite BINARY text order |
| `listByUserId(userId)` | Same order for one user. Both lists return an empty array for no matches |
| `countByUserIds(userIds)` | Map in first occurrence order including zero counts. For empty input return immediately. Otherwise bind one deduplicated JSON array to one grouped query, independent of transport decoding |
| `getById(id)` | Return the global credential or null |
| `insert(passkey)` | Insert all fields, propagating duplicate ID errors |
| `rename(id, userId, name)` | Update by both IDs and return the updated row atomically or null. Decode after updating |
| `recordUse(id, counter, backedUp, lastUsedAt)` | Overwrite these three fields even for decreasing counters. Missing IDs succeed |
| `deleteByIdForUser(id, userId)` | Return whether both IDs matched a deleted row |
| `deleteByUserId(userId)` | Delete the user's credentials and return the count |

## Passkey challenges

`create(record)` inserts the entire row and propagates duplicate ID errors. `take(id, kind, now)` atomically deletes and returns a matching row. A wrong kind leaves the row intact. Return null for a miss or a consumed row with `expiresAt <= now` in UTF-16 order. Only one concurrent caller can receive the row.

`deleteByUserId(userId)` keeps anonymous challenges. `deleteExpired(now)` deletes rows with `expires_at <= now` in SQLite BINARY order. Both return deletion counts. All four delete methods across these stores require `meta.changes` or throw `SQLite driver omitted meta.changes for <store>.<method>`, using `passkeys` or `passkeyChallenges` as the store name.

## Group

Tables `groups` and `group_members`. `name` uses NOCASE and is unique among undeleted rows. `GROUP_COLUMNS` lists `id, name, hue, created_at, deleted_at`. `toGroup` maps each column directly.

Two statements replace memberships atomically. First delete rows outside the target set, then add missing rows with `INSERT OR IGNORE`. Existing rows retain `created_at` and new rows use `now`. Write duplicate ids only once. There is no check for missing or deleted groups or users.

- `userGroupStatements(db, userId, groupIds)` builds these two statements for a user.
- `groupMemberStatements(db, groupId, userIds)` builds these two statements for a group.
- `saveGroupStatement(db, group)` builds an upsert by id. On conflict it updates `name`, `hue` and `deleted_at` while preserving `created_at`.

`SqlGroupsRepo`

| Method | Contract |
|---|---|
| `list()`, `listIncludingDeleted()`, `getById(id)` | Same as for users |
| `findByName(name)` | NOCASE match among undeleted groups |
| `create(name, hue)` | Set `id = max(id) + 1` and `created_at = now`. Return the new row. If the insert returns no row, throw `groups.create: insert returned no rows` |
| `save(group)` | Execute `saveGroupStatement` |
| `restore(groups)` | Return immediately for an empty list. If the database lacks batch support, throw `groups.restore requires atomic SQL batch support` before writing. In one atomic batch, mark existing rows for all listed ids as deleted to free their names, then upsert each group and replace its memberships. Name swaps work in any order. A final name conflict rolls back the entire batch |
| `softDelete(id)` | First look up the undeleted row. Return false if absent. Otherwise atomically delete all group memberships and set `deleted_at = now`, then return true |
| `listMemberships()` | All memberships, including those of deleted groups, as `Map<groupId, userId[]>` with both keys and values ascending. Omit groups without members |
| `setMember(groupId, userId, included)` | For true, insert only if both group and user exist and are undeleted, leaving existing memberships unchanged. For false, delete the row. Neither reports whether a row matched |
| `replaceUserGroups(userId, groupIds)`, `replaceMembers(groupId, userIds)` | Execute the corresponding replacement statements |
| `listMemberIds(groupId)` | Ascending order, including deleted users and groups |
| `listIdsByUserId(userId)` | The user's undeleted group ids in ascending order |
| `listIdsByUserIds(userIds)` | A `Map` containing every input id in order of first occurrence. Values are ascending arrays of undeleted group ids, empty for users with no groups. Empty input returns an empty Map without querying |
| `deleteMembershipsByUserId(userId)` | Return the number of deleted rows |
| `deleteAll()` | Atomically delete all rows from both tables |

## Access record

In `access_records`, `id` uses AUTOINCREMENT, preventing reuse after deletion. `(principal_type, principal_id, scope_key)` is unique. `ACCESS_RECORD_COLUMNS` lists `id, principal_type, principal_id, scope_json, sort_order, values_json, created_at, updated_at`. A migration creates an `upstreams`-scoped `Model.Use` record with id 1 for user 1.

`parseAccessRecord(row)` throws `Unknown access principal type <value>` unless `principal_type` is `user` or `group`. It parses both JSON columns (syntax errors propagate as `SyntaxError`) and returns the result after validation with `validateAccessRecordInput`.

`SqlAccessRecordsRepo`

- `assertOrderAvailable(input, existing, excludingId?)` checks `existing` after excluding `excludingId`.
  1. If any record has the same `accessScopeKey`, throw `AccessRecordConflictError('Access record already exists for this principal and scope')`.
  2. If the scope is anything other than `upstreamModel`, the check passes.
  3. If a record has the same depth, order group and `sortOrder`, throw `AccessRecordConflictError('Access record sortOrder <n> is already used at this scope level')`.
- `list()` sorts by ascending `principal_type, principal_id, sort_order, id`, placing groups before users.
- `getById(id)` returns the row or null.
- `listByPrincipal(p)` is equivalent to `listByPrincipals([p])`.
- `listByPrincipals(ps)` returns `[]` for empty input. Ordering matches `list`. Repeated input principals repeat their records.
- `save(input)` performs a read then a write.
  1. Validate the input, normalize the scope and read all records for the principal.
  2. Find the current record by scope key and exclude it when running `assertOrderAvailable`.
  3. Upsert on principal and scope key. On conflict update scope, `sort_order`, `values_json` and `updated_at`, preserving id and `created_at`.
  4. Return the written row. If the write returns no row, throw `accessRecords.save: write returned no rows`. `scope_json` contains the normalized scope and `values_json` preserves input key order.
- `replace(id, input)`
  1. Validate the input. Return null if the record is missing.
  2. If `sameModelOrderBoundary(current, input)` is true, reuse the current `sortOrder`. Otherwise use the input value. Run `assertOrderAvailable` with that value against the target principal's records, excluding `id`.
  3. Recheck in SQL during UPDATE. If the row's current principal matches the input and the scope is `upstreamModel` for the same upstream, retain the row's existing `sort_order`. Otherwise write the value from step 2. This prevents edits from undoing intervening drag-and-drop reordering. Preserve `created_at` and update `updated_at`.
  4. Return null if the row was deleted in the meantime.
- `reorderModel(upstreamId, expectedIds, ids)` uses one statement covering all `upstreamModel` records for this upstream across principals, currently ordered by `sort_order, id`.
  - Update only if the current id sequence exactly matches `expectedIds`. Set each row's `sort_order` to its index in `ids` and set `updated_at = now`. Return the updated rows in unspecified order.
  - Return null on a sequence mismatch or an empty scope.
  - If `ids` omits any in-scope id, throw `NOT NULL constraint failed: access_records.sort_order` without partial changes. Extra ids in `ids` are ignored but occupy indices.
- `delete(id)` returns whether a row matched. `deleteByPrincipal(p)` returns the deletion count. `deleteAll()` deletes all rows.

## Session

Table `sessions`. `SESSION_COLUMNS` lists `id, user_id, created_at, last_seen_at, expires_at`.

`SqlSessionsRepo`

| Method | Contract |
|---|---|
| `getByIdAndTouch(id)` | Sample UTC ISO `now` before selection. For a missing row or non-null expiry lexically at or before now, return null without writing. Otherwise update by ID alone and return the selected fields with `lastSeenAt` set to that instant. Skip user lookup, expiry recheck and update count check |
| `create(userId, expiresAt)` | Generate `id` with `generateSessionToken`. Sample UTC ISO time once for creation and last seen. Store and return the supplied expiry string or null verbatim. Skip user checks |
| `deleteById(id)` | Return whether a row matched |
| `deleteByUserId(userId)` | Return the deletion count |
| `deleteByUserIdExcept(userId, exceptId)` | Keep `exceptId` and return the deletion count |
| `deleteExpired(now)` | Delete all non-null expiries lexically at or before the supplied string. Return count or throw `SQLite driver omitted meta.changes for sessions.deleteExpired` if undefined |

The three ID-based deletes count expired sessions and treat missing counts as zero.

## Preferences and settings

`SqlSingleSignOnRepo.get()` reads singleton 1 or throws `single_sign_on_settings singleton row missing`. Return [settings](gateway-control-plane-oidc.md#settings) in wire order, including the stored secret. Only numeric 1 enables SSO. Malformed group JSON throws `single_sign_on_settings.default_group_ids_json is malformed` with the parse error as cause. Require an array of positive JS integer numbers or throw `single_sign_on_settings.default_group_ids_json must be a JSON array of positive integers`. Accept empty, repeated, unsorted and unsafe integer IDs.

`save(settings)` updates singleton 1 with all fields, encoding enabled as 1 or 0 and group IDs as JSON. Refresh `updated_at` with SQLite UTC milliseconds. Skip group and configuration checks. Return void even for a missing row.

`SqlUserPreferencesRepo` uses table `user_preferences`.

| Method | Contract |
|---|---|
| `get(userId)` | If missing, return a fresh copy of `defaultUserPreferences`. Otherwise call `parseStoredUserPreferences` with context `user_preferences.user_id=<id>` |
| `save(userId, preferences)` | Upsert the text from `serializeUserPreferences` and set `updated_at` to SQL now |
| `listAll()` | Return `{userId, preferences}` entries in ascending user id order |
| `deleteAll()` | Delete all rows |

`SqlSiteSettingsRepo` uses `site_settings` with a single row at id 1. `get()` throws `site_settings singleton row missing` if missing. `save(settings)` only runs UPDATE and silently skips a missing row. It sets `updated_at` to UTC SQL now and binds `offload_large_request_fields` as NULL, 1 or 0. Read NULL as null, 1 as true and other non-null values as false. Store nullable `publicOrigin` verbatim. Non-null values must contain at least one character. Memory storage starts with all three fields null and snapshots on read and save. A CHECK constraint allows a null siteName or a length of 1 to 64.

`SqlClientSettingsRepo` uses `client_settings` with primary key `(scope, scope_id)`. The global `scope_id` is always `global`. All reads use `parseStoredClientSettingsOverrides` with context `client_settings.<scope>:<scopeId>`.

| Method | Contract |
|---|---|
| `get(scope, scopeId)` | Return `{}` for a missing row |
| `getEffectiveLayers(userId, apiKeyId)` | Read all three layers in one query and return `{global, user, key}`, using `{}` for missing layers. The user scope id is the decimal string representation of userId |
| `listByScope(scope, scopeIds)` | A `Map` containing only existing rows. Empty input returns an empty Map without querying. Deduplicate ids |
| `save(scope, scopeId, settings)` | Delete the row if `serializeClientSettingsOverrides` returns null (no effective overrides). Otherwise upsert with `updated_at` set to SQL now |
| `listAll()` | Ascending `scope, scope_id` order (`global`, `key`, `user`) |
| `deleteAll()` | Delete all rows |

A trigger schedules a `responses` sweep for affected keys when `openaiResponsesRetentionSeconds` changes.

`SqlWebSearchConfigRepo` uses `search_config` with a single row at id 1.

- `get()` returns `{backend, tavily: {apiKey}, microsoftWebIq: {apiKey}, jina: {apiKey}, passthroughOpenAiSearch: {enabled, upstreamId, model}}` without validating the backend. The corresponding columns are `backend`, `tavily_api_key`, `microsoft_web_iq_api_key`, `jina_api_key`, `passthrough_openai_search` (=1), `alpha_search_upstream_id` and `alpha_search_model`. A missing row throws `search_config singleton row missing`.
- `save(config)` upserts all columns at id 1 and sets `updated_at` to SQL now.

## Proxy

Table `proxies`. `toProxyRecord` maps each column directly.

`SqlProxyRepo`

| Method | Contract |
|---|---|
| `list()` | Ascending `created_at` order |
| `getById(id)` | Row or null |
| `insert(input)` | Set both timestamps to `now` and return the new record. A duplicate id raises a constraint error |
| `patch(id, patch)` | Read then write. Return null if missing. Retain `name` and `url` when omitted. For `dialTimeoutSeconds` check key presence, with null clearing the value. Always update `updated_at`. Return `{record, urlChanged}`, where `urlChanged` indicates that the patch supplied a URL different from the original |
| `save(record)` | Upsert, updating `name`, `url`, `dial_timeout_seconds` and `updated_at` on conflict while preserving `created_at` |
| `delete(id)` | One statement skips deletion if any upstream (including disabled ones) contains this id in `proxy_fallback_list_json`. Return whether deletion occurred. Successful deletion cascades to backoff rows |
| `deleteAll()` | Skip reference checks |
| `findUpstreamsReferencing(id)` | Distinct upstream ids referencing this id |

### Dial backoff

Table `proxy_upstream_backoffs` has primary key `(proxy_id, upstream_id)`. Both columns are foreign keys with ON DELETE CASCADE. `toBackoffRow` maps each column directly.

`proxyDialBackoffMaxShift(policy)` returns `ceil(log2(maxDelaySeconds / initialDelaySeconds))`.

`SqlProxyBackoffRepo`

- `recordDialFailure(proxyId, upstreamId, message, policy)` uses `t = floor(now in milliseconds / 1000)`. On the first failure write `fail_count = 1` and `expires_at = t + initial`. On subsequent failures let n be the previous `fail_count` and write `fail_count = n + 1` and `expires_at = t + min(initial * 2^min(n, maxShift), max)`. Also overwrite `last_error` and set `last_error_at = t`. A single statement performs all changes. Bounding the shift prevents 64-bit overflow. A missing proxy or upstream raises a foreign key error.
- `recordDialSuccess(proxyId, upstreamId)` and `reset(proxyId, upstreamId)` delete the row.
- `resetForProxy(proxyId)` deletes all rows for the proxy.
- `listForUpstream(id)`, `listForProxy(id)` and `listAll()` include expired rows in unspecified order.

## Model alias

Table `model_aliases`. `MODEL_ALIAS_COLUMNS` lists `id, name, kind, selection, display_name, visible_in_models_list, targets, announced_metadata_json, sort_order, created_at, updated_at`.

`gateway/repo/src/model-alias-codecs.ts`

| Symbol | Behavior |
|---|---|
| `decodeAliasTargets(raw, id)` | Call `parseStoredJson` with message `model_aliases.targets JSON is malformed for id=<id>` |
| `decodeAnnouncedMetadata(raw, id)` | Same as above with message `model_aliases.announced_metadata_json JSON is malformed for id=<id>` |
| `encodeAliasTargets`, `encodeAnnouncedMetadata` | Use `JSON.stringify`, preserving key order without normalization |

- `toModelAliasRecord(row)` parses `kind` via `parseModelKind` with label `model_aliases.kind for <name>`, leaves `selection` unvalidated, maps `visible_in_models_list≠0` to true and maps SQL NULL in `announced_metadata_json` to null.
- `announcedMetadataBind(value)` writes null as SQL NULL and encodes other values.

`SqlModelAliasesRepo`

| Method | Contract |
|---|---|
| `list()` | Ascending `sort_order, created_at` order |
| `getByName(name)`, `getById(id)` | Case-sensitive match, row or null |
| `insert(record)` | Write all fields. A name conflict message must contain `UNIQUE constraint failed: model_aliases.name` so the route can return 409 |
| `update(record)` | Overwrite every field by id, including `created_at`. A missing id throws `alias <id> not found`. Name conflicts behave as above |
| `delete(id)` | Return whether a row matched |
| `deleteAll()` | Delete all rows |

## Agent setup

Table `agent_setup` has primary key `token`. Callers supply numeric timestamps. `AGENT_SETUP_COLUMNS` lists `token, user_id, configuration_json, configuration_revision, expires_at, created_at, updated_at`. `toAgentSetupRecord` maps each column directly. `AGENT_SETUP_LATEST_ORDER` sorts by `updated_at`, `created_at` and `token`, all descending. `TOKEN_COLLISION_MESSAGE` is the regular expression `/UNIQUE constraint failed: agent_setup\.token/i`.

`SqlAgentSetupRepo`

- `findByToken(token)` returns the row or null without checking expiration.
- `latestByUserId(userId)` returns the first row in the order above or null without checking expiration.
- `insertForUser({userId, token, configurationJson, now, expiresAt})` inserts at revision 1 and returns the record. If the error message matches `TOKEN_COLLISION_MESSAGE`, throw `AgentSetupTokenCollisionError`. Propagate other errors unchanged. If the insert returns no row, throw `insertForUser: insert returned no rows`. After insertion a trigger deletes other rows for the same user with `expires_at <= now`.
- `updateConfiguration({userId, token, expectedRevision, configurationJson, now, expiresAt})` updates the configuration, expiration and `updated_at` when user, token and revision all match, increments the revision by 1 and returns `{status: 'ok', record}`. On a miss, reread the token. Return `{status: 'missing'}` if missing or owned by another user, otherwise `{status: 'revision-conflict', record: current row}`.
- `renewLease({userId, token, expiresAt})` changes only `expires_at`, allowing a decrease. Return `ok` with the record or `missing`.

## gateway/repo/src/plugins-sql.ts

Table `plugins`. `PLUGIN_COLUMNS` lists `id, name, version, sha256, archive_key, manifest_json, enabled, archive_incompatible, archive_diagnostics_json, server_status, server_diagnostics_json, server_compat_fingerprint, created_at, updated_at`. `toStoredPlugin` maps columns directly, treating `=1` as true for both boolean columns and retaining JSON columns as text. `requireChanges(result, label)` throws `SQLite driver omitted meta.changes for <label>` if the driver omits the row count. The label is `plugins.<method>(<id>)`.

`SqlPluginsRepo`

| Method | Contract |
|---|---|
| `list()` | Ascending `created_at, id` order |
| `getById(id)` | Row or null |
| `insert(record)` | If the id exists, leave it unchanged and return false |
| `update(record)` | Overwrite all fields except `created_at` by id and return whether a row matched |
| `updateEvaluation(id, sha256, evaluation)` | Write the five evaluation columns only if the current `sha256` matches. Preserve `updated_at`. Return whether a row matched so evaluations of stale archives can be discarded |
| `setEnabled(id, enabled, updatedAt)`, `deleteById(id)` | Return whether a row matched |

## gateway/repo/src/scheduled-maintenance-sql.ts

Table `scheduled_maintenance` contains only the `singleton = 1` row created by a migration.

`requireSingleRowChangeCount(changes, action)` returns 0 or 1 unchanged. Otherwise it throws `<action> reported an invalid change count: <value>` (undefined appears as `undefined`).

`SqlScheduledMaintenanceRepo`

| Method | Contract |
|---|---|
| `tryClaim(token, now, staleClaimedBefore)` | If unclaimed or `claimed_at < staleClaimedBefore` (strict inequality), write token and now and return true. Otherwise return false. The action is `Scheduled maintenance claim` |
| `renew(token, now)` | Update `claimed_at` if the token still holds the lease. Otherwise throw `Scheduled maintenance lease was lost before renewal`. The action is `Scheduled maintenance renewal` |
| `release(token)` | Clear both columns if the token holds the lease. Otherwise silently skip. The action is `Scheduled maintenance release` |
