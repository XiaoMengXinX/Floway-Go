# gateway/control-plane: Login, users and API keys

See [gateway-control-plane.md](gateway-control-plane.md) for common rules, vector format and package layout and [gateway-control-plane-schemas.md](gateway-control-plane-schemas.md) for schemas.

Dependencies from `gateway/repo` include `users`, `externalIdentities`, `passkeys`, `passkeyChallenges`, `siteSettings`, `sessions`, `apiKeys`, `groups`, `accessRecords`, `userPreferences`, `clientSettings`, `upstreams.listIds`, `generateServerSecret` and `SEED_ADMIN_USER_ID` (1). See [gateway-repo-accounts.md](gateway-repo-accounts.md). Other dependencies include `gateway/dump`'s `notifyDisabledBestEffort`, `gateway/contracts`'s `defaultUserPreferences` and `CUSTOM_API_KEY_MAX_LENGTH` (4096), `libs/json`'s `encodeBase64` and `decodeForgivingBase64`, and `libs/platform`'s `timingSafeEqual`.

Contents: [1. shared](#1-shared), [2. users/wire.ts](#2-userswirets), [3. auth/routes.ts](#3-authroutests), [4. users/routes.ts](#4-usersroutests), [5. api-keys/routes.ts](#5-api-keysroutests)

## 1. shared

Vectors in `shared/testdata/vectors/` use the standard format. In `fieldValidators.json`, the third argument to `nonEmptyStringField` is a function returning `Error("<field> must be <expected>")`.

### passwords.ts

| Symbol | Value or behavior |
|---|---|
| `ITERATIONS`, `SALT_BYTES`, `HASH_BITS` | 100000, 16, 256 |
| `PASSWORD_HASH_SCHEME` | `pbkdf2-sha256` |
| `utf8` | UTF-8 encoder. Encode lone surrogates as U+FFFD |
| `deriveBits(plaintext, salt, iterations)` | PBKDF2-HMAC-SHA256 with UTF-8 password bytes and 32 output bytes |
| `hashPassword(plaintext)` | Use 16 random bytes as salt. Return `pbkdf2-sha256$100000$<base64 salt>$<base64 hash>` with the standard alphabet and padding |
| `dummyHash`, `dummyPasswordHash()` | On first call, hash the empty password and cache it in the process. Subsequent calls return the same result. Concurrent first calls share one computation. Vectors obtain it before recording, so it is absent from `random` |

`verifyPassword(plaintext, encoded)` returns a boolean and catches base64 decoding errors. Runtime errors during derivation and comparison propagate directly. Return false in any of these cases.

1. Splitting on `$` produces other than four parts or the first part differs from the scheme.
2. Converting the second part with `Number()` yields a nonfinite number or a value outside 1000 to 10000000. Both ` 1e3 ` and `0x3E8` therefore represent 1000.
3. The salt or hash fails to decode with `decodeForgivingBase64`. Whitespace and missing padding are allowed. The base64url alphabet is invalid.
4. The hash length differs from 32 bytes.
5. The recomputed result differs from the hash (fixed-length comparison).

WebCrypto integer conversion truncates fractional iterations. The salt may be empty.

### shared/api-key-tokens.ts

`BASE62` consists of `A-Z`, `a-z` and `0-9`. `randomBase62()` draws 20 uniformly distributed characters using a CSPRNG. `generateApiKeyToken()` produces `sk-<20 characters>T3BlbkFJ<20 characters>`. The contract leaves the random byte read strategy unspecified.

### shared/field-validators.ts, shared/sort-order.ts, shared/owned-key.ts

| Symbol | Behavior |
|---|---|
| `isRecord(value)` | A non-null object excluding arrays |
| `stringField(value, field, err)` (internal) | Throw `err(field, "a string")` for a non-string |
| `nonEmptyStringField(value, field, err)` | Apply `stringField` first. Throw `err(field, "a non-empty string")` if empty after trimming. Return the trimmed value |
| `nextSortOrder(existing)` | `max(-1, all sortOrder values) + 1` using floating-point arithmetic. Empty lists yield 0. NaN propagates |
| `ownedKeyForUser(c, id)` | Call `apiKeys.getById(id)` and return the key if the current user owns it, otherwise null. This includes administrators |

### shared/upstream-ids.ts

`parseUpstreamIdsValue(raw)` preserves strings verbatim without trimming and copies arrays on success. Return `{ok: true, value}` or `{ok: false, error}`.

| Condition (check elements in index order) | error |
|---|---|
| null | Success with null value |
| Non-array | `upstream_ids must be null or an array of upstream ids` |
| Element is not a nonempty string | `upstream_ids must be non-empty strings` |
| Duplicate element | `upstream_ids contains duplicate id <id>` |

| Symbol | Behavior |
|---|---|
| `loadKnownUpstreamIds()` | Set of `upstreams.listIds()` including disabled upstreams |
| `unknownUpstreamIdsError(ids, known)` | Null returns null. Unknown IDs yield `Unknown upstream(s): <joined by ", " preserving order and duplicates>` |
| `pruneUnknownUpstreamIds(ids, known)` | Preserve null. Otherwise remove unknown IDs. An empty array stays empty, allowing no upstreams |

## 2. users/wire.ts

| Function | Keys in order |
|---|---|
| `userToSessionWire` | `id`, `username`, `email` (explicit null when unset), `isAdmin`, `preferences`, `hasExternalIdentity`, `canViewPermissions`, `canViewUpstreams` |
| `userToAccountWire` | `id`, `username`, `email` (explicit null when unset), `isAdmin`, `preferences`, `createdAt` |
| `userToAccountWithGroupsWire` | Account fields plus `groupIds` |
| `userToDirectoryWire` | Account fields plus `externalIdentity`, either null or `{providerUsername}`, then numeric `passkeyCount` (including zero) |

`preferences` is a complete object with keys `quotaDisplay, language, uiTextEditor, mergeModelVariants, foldSmallSeries` in that order. These functions create new objects retaining the supplied preferences and groupIds references.

## 3. auth/routes.ts

`describeSessionUser` reads both visibility flags, preferences and the binding by user ID concurrently. `hasExternalIdentity` reflects binding presence regardless of login method or SSO settings. `openSession` runs this description alongside `sessions.create(userId, expiresAt)` and returns `{token, user}` with the session ID as token. See the [access specification](gateway-control-plane-access.md).

### POST /auth/login: authLogin

`resolveLoginUser(c)`:

- For an empty `username`, call `resolveAuthenticatedAdminKey(c, repo, password)` for ADMIN_KEY login. Success yields user 1. A missing user 1 throws (500).
- Trim the identifier before dispatch. An identifier containing `@` selects `users.findByEmail` with the lowercased address. Other nonempty identifiers select `users.findByUsername`. Both lookups ignore case and exclude deleted rows. For a missing user or password, perform an equivalent-cost verification with `dummyPasswordHash()` before failing. Otherwise verify the password.

All authentication failures yield 401 `{"error":"Invalid email, username, or password"}`. Existing credentials in the request have no effect.

On success, call `openSession` with null expiry for both password and admin key login. Any failure returns 500 and leaves any created session intact. Success returns `{token, user}` with `user` from `userToSessionWire`. Existing sessions remain unchanged. Login attempts are unlimited.

### POST /auth/logout: authLogout

For session authentication delete only that session. For admin key or API key authentication take no action. Always return `{"ok":true}`.

### GET /auth/me: authMe

Use `describeSessionUser`. Return `{user, viaApiKey, apiKey}`. `viaApiKey` indicates API key authentication. In that case `apiKey` is `{id, name}`, otherwise null.

### Passkeys

See the [route table](gateway-control-plane.md#4-route-table) and [body schemas](gateway-control-plane-schemas.md#passkey-bodies). All routes under `/api/users/me/passkeys` check authentication, then any body schema, then session access. Other authenticated methods yield 401 `Managing passkeys requires a signed-in dashboard session.`

Public credential fields are `id, name, deviceType, backedUp, transports, aaguid, createdAt, lastUsedAt`. Sort a user's keys by `createdAt`, then `id` ascending. When [originState](gateway-contracts.md#passkeys) is ready, `signal` contains `rpId, userId, userName, allAcceptedCredentialIds`. Encode the decimal user ID as unpadded base64url of UTF-8 (`1` becomes `MQ`). Use the current username and all credential IDs in list order, including an empty list. Otherwise `signal` is null.

#### WebAuthn attempts

Both start and finish handlers set `Cache-Control: no-store` on entry. Exchange JSON without cookies. Both registration handlers reject an external binding before checking the origin (400 `This account signs in through single sign-on and cannot use passkeys.`). Each handler reads the current site origin. A missing or invalid origin yields 400 `Passkeys require External URL to be configured in Site settings.` An IP yields 400 `Passkeys require a domain name or localhost as External URL; IP addresses are not supported.`

Start requires no body. Return `{challengeId, options}` with a random UUID and WebAuthn options. Store the challenge, kind, RP ID, origin and timestamps for 300 seconds. Bind registration to the session user and leave authentication anonymous. Both request preferred user verification and a 60000 ms browser timeout.

- Registration uses the site name (default `Floway`), encoded user ID and username for both user names. Require a resident key, request `none` attestation and exclude existing IDs with their transports.
- Login uses `rpId` and an empty `allowCredentials` for discoverable credentials.

After validation and availability checks, finish atomically takes the challenge by ID and kind. A wrong kind leaves the row intact. Missing, already consumed or expired attempts (including equality), changed origin or RP ID and registration user mismatches all yield the corresponding expiry error. Verification checks the challenge, origin and RP ID without requiring user verification. A failed verification consumes the attempt.

#### Registration finish

Return 400 `This passkey registration attempt has expired. Try again.` for expiry or 400 `Passkey registration verification failed. Try again.` for failed verification. A verified ID already registered anywhere yields 409 `This passkey is already registered.` Save the verified credential with its unpadded base64url COSE public key, counter, transports (default `[]`), device type, backup state, AAGUID, user ID and name. Set `createdAt` to the take time and `lastUsedAt` to null. Reload the list and return 201 `{passkey, signal}`.

#### Login finish

Business errors return 400 `{error, code}`. Only `unknown_credential` appends `rpId`.

| Code | Condition and message |
|---|---|
| `unavailable` | Origin errors above |
| `expired` | `This passkey sign-in attempt has expired. Try again.` |
| `unknown_credential` | No credential for `response.id` or no active user for its stored owner. `This passkey is no longer recognized by Floway.` |
| `verification_failed` | `Passkey verification failed. Try again.` |

Malformed stored base64url yields 500 `Stored passkey <id> has malformed publicKey`. Verify with the stored key. The counter must advance unless both counters are zero. Record the new counter, backup state and take time as `lastUsedAt`. Then open a session with null expiry and reload the user's credentials concurrently. Return `{token, user, signal}` using the standard session projection.

#### Credential management

Listing, renaming and deleting one credential work regardless of origin readiness or external binding. GET returns `{passkeys, originState, signal}`. Match the decoded credential ID and session owner for PATCH and DELETE or return 404 `Passkey not found`. PATCH returns `{passkey}`. DELETE reloads the origin and remaining credentials and returns `{ok:true, signal}`.

Administrator-only `DELETE /api/users/:id/passkeys` requires a positive integer after Number conversion (400 `Invalid user ID`). A missing user yields 404 `User not found`. An external binding yields the registration binding error. Delete the user's credentials, user-bound challenges and sessions in order, preserving the caller's session ID if present. Run all steps even with zero credentials. Return `{"ok":true}`.

## 4. users/routes.ts

See common rules for `parseUserId(raw)`. `unknownGroupsError(ids)` returns null for undefined. Compare against non-deleted groups. Unknown IDs yield `Unknown group ids: <joined by ", ">`, preserving order and duplicates.

### GET /api/users: listUsers

Return non-deleted users in ascending ID order as an array of `userToAccountWithGroupsWire`. Use `defaultUserPreferences` when a preference record is missing.

### GET /api/user-directory: getUserDirectory

Read the directory, preferences, all bindings and removed users concurrently. Batch-count credentials for the directory user IDs. Only this response includes `passkeyCount`. Return `{users, groups, memberships, removedExternalUsers}` in directory order. Map users through `userToDirectoryWire` with defaults for missing preferences. Pass groups and memberships through. Use `listRemovedUsers` rows directly with `{id, username, email, providerUsername, deletedAt}`. Each entry in `memberships` is `{groupId, userId, createdAt}`.

### POST /api/users: createUser

Proceed in order.

1. Unknown group IDs yield 400.
2. A username taken by a non-deleted user (case-insensitive) yields 400 `That username is already taken (usernames are case-insensitive).`.
3. Email defaults to null. If another active user owns the normalized email, return 400 `That email address is already in use.`. Hash the password and call `users.createNewUser`. `isAdmin` defaults to false.
4. Create an enabled API key named `Default` with a random UUID, generated token, random server secret, unrestricted upstreams and no retention period.
5. Replace memberships if `groupIds` is supplied.

Return 201 `{"user": userToAccountWithGroupsWire}`. The response omits the API key. Create no permission rules. Failures after step 3 do not roll back changes. If two requests use the same name concurrently, the latter gets a 500 UNIQUE error.

### PATCH /api/users/:id: updateUser

| Order | Condition | Result |
|---|---|---|
| 1 | Invalid ID | 400 `Invalid user ID` |
| 2 | Missing user | 404 `User not found` |
| 3 | Unknown group | 400 |
| 4 | ID is 1 and `isAdmin` is false | 400 `Cannot remove administrator access from the primary administrator.` |
| 5 | Current user's ID and `isAdmin` is false | 400 `You cannot remove your own administrator access.` |
| 6 | Username changes to another user's name | 400 as on creation |
| 7 | Another active user owns the requested email | 400 `That email address is already in use.` |
| 8 | Password supplied and an external binding exists | 400 `This account signs in through single sign-on and cannot have a password.` |

Omitting email preserves it. Explicit null clears it. Repeating the current address succeeds. Email changes alone preserve sessions.

After validation, call `users.save(next, groupIds)`. `groupIds` replaces memberships in the same transaction. Case-only renames are allowed. Even an empty body triggers a save and returns 200.

When `password` is supplied, delete all sessions for that user except the requesting session under session authentication. An administrator resetting another user's password logs them out everywhere. An administrator resetting their own password stays signed in. API keys remain unchanged.

Return `userToAccountWithGroupsWire` directly without a wrapper. Session cleanup failure after saving returns 500 and preserves account and membership changes.

### PATCH /api/users/me/email

Validate the required nullable email first. API keys yield 401 `Updating your email requires a signed-in dashboard session or admin key` for every role. A session or admin key updates the current account with the same uniqueness check as an admin edit. Return only `{"email":<normalized address or null>}`. The current session sees the saved value on `/auth/me`.

### DELETE /api/users/:id: deleteUser

1. Invalid ID yields 400 `Invalid user ID`.
2. ID 1 yields 400 `The default administrator cannot be deleted.`.
3. The current user's ID yields 400 `You cannot delete yourself.`.
4. Call `notifyDisabledBestEffort(id, "deleteUser cascade")` for each non-deleted key of that user in name order.
5. In order, soft-delete all their keys, delete sessions, passkeys and user-bound passkey challenges, delete group memberships, delete rules with the user as principal and soft-delete the user.
6. A missing or already deleted user yields 404 `User not found` after step 5 cleanup has run. Success returns `{"ok":true}`.

There is no transaction. Usernames become reusable after soft deletion. The external binding survives and blocks subsequent provider login.

### DELETE /api/users/:id/external-identity

`releaseRemovedUser` checks the ID first (400 `Invalid user ID`). If `releaseRemoved` returns false, including active users and already released identities, return 404 `No deleted user with a single sign-on account has this ID.` Success returns `{"ok":true}`. The next provider login creates a separate account with a fresh ID.

### PATCH /api/users/me/preferences: updateOwnPreferences

API key authentication yields 401 `Preferences require a signed-in dashboard session or admin key`. Read current preferences, overwrite fields present in the body, save and return `{"preferences": complete preferences}`.

### PATCH /api/users/me/password: changeOwnPassword

| Order | Condition | Result |
|---|---|---|
| 1 | Authentication without a session | 401 `Changing your password requires a signed-in dashboard session` |
| 2 | External binding exists | 400 `This account signs in through single sign-on and cannot have a password.` |
| 3 | Account has no password | 400 `This account has no password set; ask an admin to reset it.` |
| 4 | Current password mismatch | 400 `Current password is incorrect` |

On success, save the new hash, delete the user's other sessions and return `{"ok":true}`. Case 4 uses 400 because the dashboard treats 401 as session expiration and signs the user out.

## 5. api-keys/routes.ts

All routes handle only the current user's keys. Even administrators get the same result for another user's key as for a missing key, 404 `Key not found`.

Keys of `apiKeyToJson(key, knownUpstreamIds, clientSettings)`: `id`, `name`, `key` (plaintext), `enabled`, `created_at`, `last_used_at` (null if absent), `upstream_ids` (via `pruneUnknownUpstreamIds`), `dump_retention_seconds`, `client_settings` (`{}` if unset). Never output the server secret.

### Writing keys

| Symbol | Behavior |
|---|---|
| `GENERATED_KEY_RETRIES` | 5 |
| `keyWriteError(status, error)` | Return `{ok: false, status, error}` with status 400, 409 or 500 |
| `duplicateKeyError()` | 409 `An API key with that raw key already exists.` |
| `normalizeCustomKey(value)` | A non-string or blank trimmed value yields 400 `custom_key is required when key_source is custom`. Over 4096 code units after trimming yields 400 `custom_key must be at most 4096 characters`. Otherwise return `{ok: true, key: trimmed value}`. The schema already limits input to 4096 code points, so only values containing non-BMP characters can reach the second error |
| `isRawKeyUniqueConstraint(error)` | Message matches `/UNIQUE constraint failed: api_keys\.key(?:\b\|$)/i` (`\|` represents one vertical bar). Names like `api_keys.key_…` do not match |
| `findAnyByRawKey(rawKey)` | Search all keys, including deleted keys, for the exact raw value |
| `saveGeneratedKey(template)` | Up to five attempts. Generate a token and retry if it exists. Also retry raw key UNIQUE errors on save. Propagate other errors immediately. Exhaustion yields 500 `{"error":"Could not generate a unique API key; try again."}` |
| `saveCustomKey(template, rawKey)` | Return 409 if another key uses the value or saving raises a raw key UNIQUE error. Allow the same ID as the template. Other keys of the same user still conflict |

`saveCustomKey` and `saveGeneratedKey` construct a new record from the template and new raw key. Successful saves return `{ok: true, key: record}`.

In `writeKeyForRequest(template, {key_source, custom_key})`, `key_source` defaults to `generate`. If the source differs from `custom`, supplying `custom_key` (even an empty string) yields 400 `custom_key is only valid when key_source is custom`.

### GET /api/keys: listKeys

Fetch the current user's non-deleted keys and known upstream IDs in parallel. Then call `clientSettings.listByScope` with the key ID list. Sort by name (`compareApiKeysByName`) and return an array of `apiKeyToJson`.

### POST /api/keys: createKey

1. Unknown upstreams in `upstream_ids` yield 400 with the text from `unknownUpstreamIdsError`. Skip user permission checks for those upstreams.
2. Create a key with a random UUID and random server secret. `enabled` defaults to true and other fields default to null. Save via `writeKeyForRequest`.
3. Save `client_settings` if supplied. An empty object creates no row. If saving settings fails, the key already exists and the response is 500.
4. Return 201 `apiKeyToJson`.

`name` is untrimmed and need not be unique.

### POST /api/keys/:id/rotate: rotateKey

After checking ownership, call `writeKeyForRequest` with the existing key as template. Only the raw key changes. Preserve the server secret and all other fields, including disabled status. Once changed, the old value cannot authenticate new requests. After saving, fetch known upstream IDs and the key's client settings in parallel and return `apiKeyToJson`.

### PATCH /api/keys/:id: updateKey

1. No known fields yields 400 `Provide a new name, enabled state, upstream selection, request retention, or client settings to update.` before the ownership check.
2. Ownership failure yields 404.
3. If supplied, `upstream_ids` containing unknown IDs yields 400.
4. If fields besides `client_settings` are present, call `apiKeys.update` to write only supplied fields. Concurrent deletion throws `API key was deleted during update: <id>` (500).
5. Replace `client_settings` in full if supplied. `{}` deletes settings. If omitted, read current settings. If reading or writing settings fails, the step 4 update stands and subsequent notification is skipped.
6. Call `notifyDisabledBestEffort(id, "updateKey retention disable")` only when retention changes from non-null to null. Other changes trigger no notification.
7. Return `apiKeyToJson`.

### DELETE /api/keys/:id: deleteKey

Call `notifyDisabledBestEffort(id, "deleteKey")` first, then soft-delete and return `{"ok":true}` regardless of whether retention is enabled. Only log broker failures.
