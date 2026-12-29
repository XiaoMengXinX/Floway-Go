# gateway/access-control

Data model, validation, and resolution for access rules. All processing runs in memory without I/O. See `zod-behavior.md` for Zod behavior.

Depends on `zod`. JavaScript behavior includes RegExp without flags, `JSON.stringify`, Map and Set insertion order, and `localeCompare('en', { numeric: true })`.

## Vector format

Ordinary functions use the format in `docs/spec/README.md`. Represent `evaluation.targetGroups` as `{"$set": [...]}`. For schema vectors, `result` is `{success, data}` or `{success, issues, errorMessage}`.

`createAccessResolver.json` contains scenarios. `args[0]` holds records. Each step in `steps` has an `op` (`planModelUse` or `satisfies`), `args`, and `result`. Scenarios that fail during construction contain only `error`.

`constants.json` lists exported constants by `name`. `error.name` records the class name.

## Types

| Type | Shape |
|---|---|
| `AccessPrincipal` | `{kind: 'user' \| 'group', id: number}` |
| `ModelPattern` | `{kind: 'exact' \| 'regex', value: string}` |
| `AccessScope` | See the next table |
| `ResolveScope` | All scopes except `self` in `AccessScope` |
| `AccessTarget` | The four scopes `upstream`, `upstreamModel`, `user`, and `group` |
| `AccessValues` | Every permission is optional. `Upstream.Edit` takes `'off' \| 'models' \| 'full'` and the others take booleans |
| `AccessRecordInput` | `{principal, scope, sortOrder, values}` |
| `AccessRecord` | Input plus `id: number`, `createdAt: string`, and `updatedAt: string` |
| `AccessEvaluation` | `{targetGroups: Set<number>, subjectUserId?: number}`. `targetGroups` lists the target user's groups. `subjectUserId` identifies the user initiating the check |
| `AccessRequirement` | `{permission}`, with an additional `Upstream.Edit` requirement of `level: 'models' \| 'full'` |
| `AccessCheck` | `{target: AccessTarget, requirement}` |
| `PermissionDecision` | `{kind: 'effective'}` or `{kind: 'overridden', by: AccessRecord}` |
| `PermissionDecisions` | Partial mapping from permissions to decisions |
| `AccessResolution` | `{values: AccessValues, records: AccessRecord[], decisions: [{recordId, permissions}]}` |
| `ModelUsePlan` | See `planModelUse` |

## types.ts

### Rules by scope kind

The table covers `accessScopeKey`, `canonicalAccessScope`, `accessScopeDepth`, `accessScopeOrderGroup`, and `permissionsForScope`.

| Scope (fields) | key | depth | order group | permissions (in order) |
|---|---|---|---|---|
| `self` | `self` | 4 | `self` | `Permission.View` |
| `upstreams` | `upstreams` | 1 | `upstream` | `Model.Use`, `Upstream.View`, `Upstream.Edit` |
| `upstream` (`upstreamId`) | `["upstream",id]` | 2 | `upstream` | Same as above |
| `upstreamModel` (`upstreamId`, `model`) | `["upstreamModel",id,model.kind,model.value]` | 3 | `upstream:` plus `upstreamId` | `Model.Use` |
| `users` | `users` | 1 | `user` | `User.ViewStats`, `Permission.View` |
| `user` (`userId`) | `["user",userId]` | 2 | `user` | Same as above |
| `groups` | `groups` | 1 | `group` | `Permission.View` |
| `group` (`groupId`) | `["group",groupId]` | 2 | `group` | `User.ViewStats`, `Permission.View` |

- `accessScopeKey(scope)` uses compact `JSON.stringify` array text for parameterized scopes and returns the kind directly for all others.
- `canonicalAccessScope(scope)` returns a fresh object containing only the listed fields, with `kind` first and the remaining fields in table order. It also rebuilds `model` as `{kind, value}`.
- `accessScopeOrderGroup(scope)` groups rules that share a sort order space.

### Constants and helpers

| Symbol | Behavior |
|---|---|
| `ACCESS_PERMISSIONS` | `Model.Use`, `Upstream.View`, `Upstream.Edit`, `User.ViewStats`, `Permission.View` in fixed order |
| `upstreamEditLevelRank` | `off` 0, `models` 1, `full` 2 |
| `groupRuleAppliesToMembers` | Only `User.ViewStats` is true. All others are false |
| `AccessRecordConflictError` | Error subclass with `name` set to `AccessRecordConflictError` and a caller-supplied message |
| `sameModelOrderBoundary(left, right)` | Returns true if both scopes are `upstreamModel`, their `upstreamId` values match, and the principal kind and id match. Ignores the model pattern |
| `administratorAccessValues(scope)` | Lists all permissions in `permissionsForScope` order, with `Upstream.Edit` set to `'full'` and all others true |
| `accessValueSatisfied(value, requirement)` | Returns false for undefined values. `Upstream.Edit` requires a rank at least as high as requested. Other values must strictly equal true |

### `validateAccessRecordInput(input)`

Returns nothing. Checks run in order and throw on the first failure.

1. If `sortOrder` is not an integer or is negative, throw `Access record sortOrder must be a nonnegative integer`.
2. If `values` has no own properties, throw `Access record must set at least one permission`.
3. Check each entry in the key order of `values`.
   - A permission outside the scope throws `${permission} is not valid for ${scope.kind}`.
   - An `Upstream.Edit` value outside the three levels throws `Upstream.Edit must be off, models, or full`.
   - A non-boolean value for any other permission throws `${permission} must be a boolean`. This includes keys with undefined values.
4. For `upstreamModel` scopes, an empty pattern throws `Model pattern must not be empty`. For kind `regex`, compile a JavaScript RegExp and propagate the engine's `SyntaxError` on failure.

The preceding validation errors have type `Error`.

### RegExp error messages

Compilation failures reach the HTTP client verbatim in the format `Invalid regular expression: /${pattern}/: ${reason}`. The pattern remains unescaped, including newlines. With empty flags, the colon immediately follows the second slash. Observed reasons follow.

| Reason | Example pattern |
|---|---|
| `Unterminated character class` | `[` |
| `Unterminated group` | `(`, `(?:`, `(?i:a` |
| `Unmatched ')'` | `)` |
| `Nothing to repeat` | `*`, `+a`, `a**`, `{1}`, `a{1}{2}` |
| `numbers out of order in {} quantifier` | `a{2,1}` |
| `\ at end of pattern` | `\` |
| `Duplicate capture group name` | `(?<n>a)(?<n>b)` |
| `Invalid capture group name` | `(?<1>a)`, `(?<n` |
| `Invalid named capture referenced` | `\k<x>(?<n>a)` |
| `Range out of order in character class` | `[b-a]` |
| `Invalid group` | `(?`, `(?z:a)`, `(?#c)`, `(?P<n>a)` |
| `Invalid quantifier` | `(?<=a)*` |
| `Repeated flag in flag group` | `(?ii:a)` |
| `Invalid flag group` | `(?-:a)` |

Non-Unicode mode accepts permissive syntax such as `a{`, `a{,3}`, `]`, `}`, `\_`, `\8`, `\x`, `\k<x>` (without named groups), `[\d-x]`, `[]`, `[^]`, `(?=a)*`. Duplicate capture names in different alternatives and `(?i:a)` are also valid. In this mode `\p{L}` matches literal text instead of a Unicode property.

## schemas.ts

All fields are required unless noted. Objects discard unknown keys unless marked strict.

| Schema | Rules |
|---|---|
| `positiveInteger` (internal) | number, checked against `int` then `positive` |
| `accessPrincipalSchema` | Union discriminated by `kind` with options `user` and `group`. `id` uses `positiveInteger` |
| `modelPatternSchema` | Discriminated by `kind` with options `exact` and `regex`. `value` is a string of at least one character. The `regex` option compiles value in superRefine. On failure it adds a `custom` issue with the RegExp error message and `path` pointing to the object itself |
| `accessScopeSchema` | Discriminated by `kind` with options in order `self`, `upstreams`, `upstream`, `upstreamModel`, `users`, `user`, `groups`, `group`. `upstreamId` has at least one character. `userId` and `groupId` use `positiveInteger`. `model` uses `modelPatternSchema` |
| `accessTargetScopeSchema` | Same as above excluding `self` |
| `accessValuesSchema` | Strict. Fields in order are `Model.Use`, `Upstream.View`, `Upstream.Edit`, `User.ViewStats`, `Permission.View`, all exactOptional. `Upstream.Edit` is an enum of `off`, `models`, `full`. The others are booleans |
| `accessRecordInputSchema` | Strict. Fields in order are `principal`, `scope`, `sortOrder` (number, `int`, `nonnegative`), `values`. A subsequent superRefine calls `validateAccessRecordInput` and converts exception messages to a `custom` issue with `path` set to `[]` |

These rules interact as follows.

- For a regex pattern with empty `value`, the length issue allows validation to continue. The empty pattern still reaches regex compilation, and the full record also receives `Model pattern must not be empty`.
- An invalid regex produces two issues in `accessRecordInputSchema`. The RegExp message appears first with `path` set to `["scope","model"]`, then again with `path` set to `[]`.
- When `values` contains only unknown keys, validation reports them first and then reports `Access record must set at least one permission` because refinement sees the object after unknown keys have been stripped.
- A type error in a required field prevents refinement.

## resolution.ts

### Preprocessing

`createAccessResolver(records)` first computes each record's scope key and compiles a RegExp for regex model scopes. An invalid pattern throws `SyntaxError` during construction. It then groups records by scope key, preserving input order within buckets. Each bucket's `order` is its minimum `sortOrder` and its `id` is its minimum record id.

Index buckets by kind. Sort model buckets for the same upstream by ascending `(order, id)`, interleaving exact and regex buckets.

The returned object has three methods, `resolve`, `satisfies`, and `planModelUse`. The resolver stays immutable after construction and supports concurrent reads. RegExp instances have neither the `g` nor the `y` flag, so matching is stateless.

### Candidate buckets

Candidate buckets appear in descending priority for each target scope.

| Target | Candidate order |
|---|---|
| `upstreams` | `upstreams` |
| `upstream` | The upstream, then `upstreams` |
| `upstreamModel`, exact | Matching model buckets for the upstream in sorted order (equality for exact, search for regex), then the upstream, then `upstreams` |
| `upstreamModel`, regex | Only the model bucket with an identical scope key, then the upstream, then `upstreams`. No regex overlap check |
| `users` | `users` |
| `groups` | `groups` |
| `group` | The group, then `groups` |
| `user` | `self` (only if `userId` equals `subjectUserId`), the user, each group in `targetGroups`, then `users` |

For `user` targets, `precedenceDepth` assigns `self` depth 4 and `user` depth 3. Other scopes use `accessScopeDepth`, giving `group` depth 2 and `users` depth 1. Group ties use English numeric comparison of scope keys, equivalent to ascending numeric `groupId` regardless of `targetGroups` insertion order or `sortOrder`.

### Internal functions

| Symbol | Behavior |
|---|---|
| `valueRank(value)` | Booleans map to 0 or 1. Levels use `upstreamEditLevelRank` |
| `precedenceDepth(scope)` | `user` has depth 3. Others use `accessScopeDepth` |
| `isSelfUserScope(scope, subjectUserId)` | Scope is `user` and ids match |
| `isGroupScope(scope)` | Kind is `group` |
| `eligibleRows(bucket, target, permission, targetGroups)` | Select bucket records setting the permission. For a `user` target and `group` record scope, also require `groupRuleAppliesToMembers` to be true and `targetGroups` to be nonempty |
| `selectRepresentative(rows)` | If any records have a user principal, retain only those. Otherwise retain all. Choose the highest-ranked retained record as representative, breaking ties by earliest occurrence. Return the retained records and representative |
| `winningSelection(buckets, target, permission, targetGroups)` | Return the selection from the first bucket with eligible records, or null if none |
| `resolveBuckets(prepared, buckets, scope, targetGroups)` | Generate `AccessResolution` as described below |

More specific scopes take precedence. Within a bucket, individual rules outrank group rules. Among group rules, the maximum value wins. Selection runs independently for each permission.

### `resolve(scope, evaluation)`

1. `records` contains records from all candidate buckets in input order regardless of effectiveness. Return the original references.
2. Evaluate each permission in `permissionsForScope(scope)` order. Without a selection, `Upstream.Edit` defaults to `'off'` and the others to false. Produce no decision.
3. With a selection, `values` takes the representative's value. Write a decision for each record in `records` that sets the permission and meets the membership rules above. Retained records receive `{kind: 'effective'}` and others receive `{kind: 'overridden', by: representative record}`. Lower-valued group rules retained in the same bucket still receive `effective`.
4. `decisions` corresponds one-to-one with `records` in the same order. Records with no relevant decisions receive an empty object.

### `satisfies(scope, requirement, evaluation)`

Select for one permission. Return false without a selection, otherwise return `accessValueSatisfied(representative value, requirement)`.

### `planModelUse(evaluation)`

Build a plan for batch `Model.Use` checks across upstreams.

| Field | Meaning |
|---|---|
| `globalAllowed` | The `upstreams` scope satisfies `Model.Use` |
| `upstreamsWithModelRules` | At least one model rule for the upstream sets `Model.Use` |
| `upstreamsWithModelGrants` | At least one such rule sets it to true |
| `candidateUpstreamIds` | Populate only when `globalAllowed` is false. Start with upstreams that have their own rules and satisfy `Model.Use`, then add all of `upstreamsWithModelGrants` |
| `deniedUpstreamIds` | Populate only when `globalAllowed` is true. Include upstreams with their own rules that fail `Model.Use` and are absent from `upstreamsWithModelGrants` |

Each Set follows first occurrence of upstreams. Model rule counts ignore principal and precedence, so the result is an upper bound for further per-model checks.

### Top-level functions

- `resolveAssignments(records, scope, evaluation)` creates a resolver and calls `resolve`.
- `resolveEffectiveAssignments({records, scope, targetGroups, isAdmin, subjectUserId})` resolves as above, then checks the following in order.
  1. If `isAdmin` is true, keep `records`, replace `values` with `administratorAccessValues(scope)`, and set `decisions` to an empty array.
  2. If the target differs from the subject, return the result unchanged.
  3. If the target is the subject, force `User.ViewStats` to true and remove `User.ViewStats` from every decision.

Callers should supply only the target principal's individual rules and the rules of groups they belong to. This module leaves that filtering to callers.
