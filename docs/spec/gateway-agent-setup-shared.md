# gateway/agent-setup/shared

Agent Setup configuration schemas, endpoint normalization, Pi thinking level mapping, and persistence interfaces.

Dependencies include `zod` and the type exported by `@floway-dev/upstream-shared` as `GenerationModelInfo`. JavaScript behavior includes WHATWG URL parsing and serialization, RegExp, and Set insertion order.

Vectors live in `internal/gateway/agentsetup/shared/testdata/vectors/`. Schema `result` is `{success, data}` or `{success, issues, errorMessage}`. Vectors for the two error classes record `name` and `message` after construction.

## configuration.ts

### Helpers

- `opaqueOptionalString` (internal schema) accepts a nullable string with at least one character and no U+0000. Empty strings produce a length error. NUL produces `custom` with message `must not contain a NUL character`. null means unset. The key is required.
- `resolveAgentSetupProvider(provider)` returns `floway` for an empty string and all other values unchanged, without trimming.

### `agentSetupProviderSchema`

Check strings in order for a minimum length of 1, maximum length of 64, and a match against `/^[a-z0-9][a-z0-9._-]*$/`. Report all failures. An empty string produces both length and format issues.

### `agentSetupConfigurationSchema`

Objects at every level are strict and require every key. Validation and output follow the field order below.

| Path | Rules |
|---|---|
| `apiKeyId` | String of at least one character |
| `claudeCode.model`, `.defaultFableModel`, `.defaultOpusModel`, `.defaultSonnetModel`, `.defaultHaikuModel` | `opaqueOptionalString` |
| `claudeCode.effortLevel` | `low`, `medium`, `high`, `xhigh`, or null |
| `claudeCode.cleanupPeriodDays` | Numeric `180`, `365`, `99999`, or null. The three literals form a union whose mismatch message is `Invalid input` |
| `claudeCode.optOutAiAttribution`, `.disableAutoMemory`, `.disableAgentView`, `.disableArtifact`, `.modelDiscovery` | boolean |
| `codex.model`, `codex.reasoningEffort` | `opaqueOptionalString` |
| `pi.model` | `opaqueOptionalString` |
| `pi.provider` | `agentSetupProviderSchema` or an empty string |
| `pi.thinkingLevel` | A member of `piThinkingLevels` or null |
| `pi.retry` | `retrySchema` |
| `omp.model`, `omp.provider`, `omp.retry` | Same as the corresponding `pi` fields, omitting `thinkingLevel` |

`retrySchema` (internal) is a strict object. `enabled` is a nullable boolean and `maxRetries` is a nullable nonnegative safe integer.

`provider` is a union of two options. Under union rules, malformed nonempty strings return provider schema issues directly. Non-string values produce `Invalid input`.

A null model or effort clears the managed selection. A null `pi.thinkingLevel` or either null `retry` preserves the agent's existing setting. `modelDiscovery` toggles Claude model discovery.

### `defaultAgentSetupConfiguration(apiKeyId)`

Return a new object with `apiKeyId` copied unchanged without validation. `claudeCode.modelDiscovery` is true and other booleans are false. `pi.provider` and `omp.provider` are empty strings. All remaining values are null. Key order follows the schema.

## extension-endpoint.ts

`InvalidAgentSetupEndpointError` extends Error and leaves `name` unset, so the `name` property remains `Error`. Callers identify it by class.

`normalizeAgentSetupEndpoint(endpoint)` runs these steps in order.

1. Parse as a WHATWG URL without a base. On failure throw `The endpoint must be an absolute URL` with the original exception as cause.
2. If the protocol is neither `http:` nor `https:`, throw `The endpoint must use HTTP or HTTPS`.
3. If any of username, password, search, or hash is nonempty, throw `The endpoint must contain only an origin and path`.
4. Return the serialized URL with all trailing `/` characters removed.

All three failures throw `InvalidAgentSetupEndpointError`. A bare `?` or `#` leaves search or hash empty, so it passes validation and remains in the result, as in `https://h/?`.

WHATWG serialization lowercases and IDNA-encodes the host, expands abbreviated IPv4 addresses, omits default ports, resolves `.` and `..` in paths, percent-encodes spaces and non-ASCII characters, treats backslashes as slashes, and removes surrounding whitespace. Existing percent escapes retain their original case.

## pi-thinking.ts

`piThinkingLevels` lists `off`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max` in fixed order.

`piThinkingLevelMap(reasoning, modelId)` returns `{supported: true, map}` or `{supported: false, message}`. `map` always contains all seven levels in the order above, initially all null. A null value hides that level in Pi.

Use the first matching case.

1. If `effort.supported` is nonempty, proceed as follows.
   1. Except for `off`, map each standard level present in `supported` to itself.
   2. Deduplicate nonstandard efforts in first-seen order to form the custom list. In `supported`, `off` is a standard level and is therefore ignored here.
   3. If the default effort is custom, place it in `medium` first. If `medium` is occupied, use the first free slot in the order `low`, `medium`, `high`, `minimal`, `xhigh`, `max`.
   4. Place each remaining custom effort in sequence in the first available slot using the same order.
   5. If no slot is available at any step, return `supported: false` with message `Pi cannot represent all reasoning efforts for model ${modelId}`.
   6. If `can_disable` is true, set `off` to the following value. If `budget_tokens` is present or `adaptive` is true, use `off`, otherwise use `none`.
2. With `budget_tokens` present, map `minimal`, `low`, `medium`, and `high` to themselves. If `can_disable` is true, set `off` to `off`.
3. If `adaptive` is true, map `high` to itself. If `can_disable` is true, set `off` to `off`.
4. Otherwise, including when reasoning is absent, map only `off` to `off`.

Treat `effort` with empty `supported` as absent.

## repository.ts

`AgentSetupTokenCollisionError` takes no constructor arguments, sets `name` to `AgentSetupTokenCollisionError`, and uses message `Agent Setup token collided with an existing lease`.

`AgentSetupRecord` has fields `token` (globally unique primary key), `userId`, `configurationJson` (string), `configurationRevision`, `expiresAt`, `createdAt`, `updatedAt`. All timestamps use Unix milliseconds. A user can have multiple records simultaneously.

| Result type | Values |
|---|---|
| `AgentSetupMutation` | `{status:'ok', record}`, `{status:'missing'}`, `{status:'revision-conflict', record}`. On conflict, record is the current record |
| `AgentSetupRenewal` | `ok` or `missing` |

`AgentSetupRepository` defines the following interface contract.

| Method | Contract |
|---|---|
| `findByToken(token)` | Return the record or null |
| `latestByUserId(userId)` | Take the first record sorted by `updatedAt`, `createdAt`, and `token`, all descending, regardless of expiration. Return null if none |
| `insertForUser({userId, token, configurationJson, now, expiresAt})` | Insert a record with revision 1. May also remove expired records for the same user while preserving unexpired records and the new record. Throw `AgentSetupTokenCollisionError` if the token already exists |
| `updateConfiguration({userId, token, expectedRevision, configurationJson, now, expiresAt})` | Write only the record for `(userId, token)`. On revision match, update configuration, expiration, and `updatedAt` and increment revision by 1. Expired records still present remain writable |
| `renewLease({userId, token, expiresAt})` | Update only `expiresAt`, preserving `updatedAt` and revision. Expired records still present can be renewed |
