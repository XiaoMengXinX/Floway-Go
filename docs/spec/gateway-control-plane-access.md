# gateway/control-plane: Permissions and groups

See [gateway-control-plane.md](gateway-control-plane.md) for common rules, [gateway-control-plane-schemas.md](gateway-control-plane-schemas.md) for schemas and [gateway-access-control.md](gateway-access-control.md) for rule resolution.

Dependencies from `gateway/access-control` include `createAccessResolver`, `permissionsForScope`, `resolveEffectiveAssignments` and `AccessRecordConflictError`. From `gateway/repo` they include `accessRecords`, `singleSignOn`, `groups`, `users`, `upstreams`, `upstreamModels.countActiveByUpstream`, `userPreferences` and `readUserDirectory`.

Vectors for `checkMany`, `resolveUpstreamAccesses` and `permissionView` call functions directly against `base.json` plus `sql`. The user in `args` contains only `{id, isAdmin}`. The `assertCompatible` cases call `checkMany(subject, checks)`. For `loadPermissionViewContext`, compare only the two returned sets. In `permissionView.json`, the argumentless `permissionViewVisiblePrincipals` uses ordered sets with userIds [3, 1] and groupIds [2]. Function cases in `principalOrder.json` supply either both sets directly or the subject and sql needed for the query. Cases with steps are route scenarios.

## 1. access-control/check.ts

A user's rules come from an ordered list of principals, starting with the user and followed by their non-deleted groups in ascending ID order.

| Symbol | Behavior |
|---|---|
| `assertCompatible(target, requirement)` | If the permission falls outside `permissionsForScope(target)`, throw `Error("<permission> is not valid for <target.kind>")` |
| `loadSubjectAccessResolver(subject)` | Read the rules for the principals above and return `createAccessResolver` |

`checkMany(subject, checks)` returns a boolean array the same length as `checks`.

1. Run `assertCompatible` on every item first, even for administrators.
2. Grant access immediately if the subject is an administrator or if the permission is `User.ViewStats` and the subject is the target. Skip database queries if all checks pass immediately. An empty list returns `[]`.
3. Otherwise, look up the subject's groups first. Then fetch the subject's rules and the groups of all distinct target users in parallel, including targets that passed immediately. Apply `resolver.satisfies` per item. For user targets, `targetGroups` contains that user's groups. For other targets it is empty. Set `subjectUserId` to the subject's ID.

Target existence is unchecked.

## 2. access-control/upstream-edit.ts

`UpstreamAccess` has the shape `{view: boolean, edit: "off" | "models" | "full"}`.

| Function | Behavior |
|---|---|
| `resolveUpstreamAccesses(subject, ids)` | Return `Map<id, UpstreamAccess>` in input order. Administrators get `{view: true, edit: "full"}` for every ID without a query. For others, check `Upstream.View` and both `Upstream.Edit` levels (`models` and `full`) for each ID |
| `canViewUpstreams(subject)` | True for administrators. Otherwise at least one upstream in the database must have `view` set to true or `edit` other than `off` |
| `resolveUpstreamEditLevel(subject, id)` | The `edit` level for one upstream |
| `fullUpstreamActionError(subject, id)` | See below |

Kind-specific routes use `fullUpstreamActionError`, which returns null or `{status, error}`.

- An empty `id` string denotes an unsaved record. Return null for administrators and `{403, "Creating upstream credentials requires administrator privileges"}` for others.
- Otherwise run `resolveUpstreamEditLevel` and `upstreams.getMetaByIds([id])` in parallel. Require full Edit access and an existing upstream. Return `{404, "Upstream not found"}` on failure, even for administrators.

## 3. access-control/permission-view.ts

`PermissionViewContext` has the shape `{directory, userIds, groupIds}`. The two sets identify principals whose permissions the current user may view.

`loadPermissionViewContext(subject)`:

1. Call `readUserDirectory` (non-deleted users and groups, all memberships) and organize members by group.
2. Include all users and groups for administrators.
3. For others, `userIds` contains users satisfying `Permission.View`. An empty `targetGroups` set prevents group-targeted rules from extending to members. A `self` rule applies to the subject. Populate `groupIds` first with groups directly satisfying `Permission.View`, then with groups containing any visible user.

| Function | Behavior |
|---|---|
| `hasPermissionViewTarget(context)` | Either set is nonempty |
| `canViewPermissions(subject)` | True for administrators, otherwise the preceding result |
| `canViewPrincipal(subject, principal)` | Always true for administrators, even for nonexistent principals. For others check the corresponding set |
| `permissionViewVisiblePrincipals(context)` | Users first, then groups, each in set insertion order. For non-administrators, directly visible groups precede groups added through membership. Each batch follows directory order. Keep the first position of each duplicate ID |

## 4. access-control/routes.ts

| Internal function | Behavior |
|---|---|
| `parseRecordId(raw)` | See common rules |
| `principalError(input)` | Return `Unknown <kind> principal <id>` for a missing or deleted principal, otherwise null |
| `loadPermissionSnapshot(c)` | Visibility context and `accessRecords.listByPrincipals(visible principals)`. Return null if no principal is visible |

### GET /api/access-records: listAccessRecords

A null snapshot yields 403 `{"error":"Permission view access required"}`. Otherwise return an array of visible rules in `listByPrincipals` order (groups first).

Rule keys: `id`, `principal`, `scope`, `sortOrder`, `values`, `createdAt`, `updatedAt`.

### GET /api/permissions: getPermissionsData

Same permissions as above. Return `{records, directory, upstreams}`.

`directory` comes from `projectPermissionDirectory(context, records, admin)` and has keys `users`, `groups`, `principalUserIds`, `principalGroupIds`.

- Show administrators all users and groups. For others include the visible sets plus IDs referenced in `records` by `user` and `group` scopes.
- `groups` contains group fields plus `memberIds`. Administrators receive all members. Others receive only visible users. Permission to view a group alone does not grant access to all its members.
- `users` uses `userToAccountWithGroupsWire`. Include in `groupIds` only groups reflected in the returned `memberIds`.
- `principalUserIds` and `principalGroupIds` contain the visible sets in directory order.
- The directory excludes deleted users and groups. Ignore scope references to them.

`upstreams` comes from `permissionUpstreamOptions(records, admin)`. Include all upstreams for administrators or if any visible rule has scope `upstreams`. Otherwise include upstreams referenced by `upstream` and `upstreamModel` scopes. Each item is `{id, name, kind, enabled, hue, modelCount}` in standard order. Take `modelCount` from `countActiveByUpstream` or use null if absent.

### POST /api/access-records: createAccessRecord

Return 400 for a missing principal. Then call `accessRecords.save` and return 201 with the rule. An existing principal and scope pair triggers an overwrite, retaining the original ID and status 201. Return 409 with the exception message for `AccessRecordConflictError`. Skip existence checks for upstreams, users and groups referenced by the scope.

### PUT /api/access-records/:id: updateAccessRecord

Check in order. An invalid ID yields 400 `Invalid permission rule ID`, a missing principal yields 400, a null result from `accessRecords.replace` yields 404 `Permission rule not found` and a conflict yields 409. Return the rule on success. Principal errors thus take precedence over missing rules.

### DELETE /api/access-records/:id: deleteAccessRecord

An invalid ID yields 400 as above, a miss yields 404 and success returns `{"ok":true}`.

### POST /api/access-records/reorder: reorderAccessRecords

1. If `expectedIds[0]` is missing or its scope differs from `upstreamModel`, return 409 `Only model-level rules within the same upstream can be reordered.`.
2. Call `accessRecords.reorderModel(upstreamId, expectedIds, ids)` across all model rules for that upstream, covering all principals. A null result yields 409 `Rules changed since last load. Refresh and try reordering again.`.
3. Success returns `{"records": updated rules}` with unspecified array order.

### POST /api/access-resolve: resolveAccess

1. If `canViewPrincipal` is false, return 404 `Principal not found`.
2. A missing principal yields 404 `user not found` or `group not found`. Only administrators can reach this case.
3. Collect rules, including the principal's groups for user principals. Remove the rule identified by `excludeRecordId`.
4. If the scope targets the user themself, set `targetGroups` to their groups. Otherwise use an empty set.
5. Return the result of `resolveEffectiveAssignments` with keys `values`, `records`, `decisions`. Take `isAdmin` from the principal and supply `subjectUserId` only for user principals.

## 5. groups/routes.ts

See common rules for `parseGroupId(raw)`. `unknownMembersError(ids)` compares IDs against non-deleted users and returns `Unknown user ids: <joined by ", ">` for unknown IDs. `groupWire(group)` contains group fields plus `memberIds` (queried again in ascending order).

Group keys: `id`, `name`, `hue`, `createdAt`, `deletedAt`, `memberIds`.

| route | Behavior |
|---|---|
| `GET /api/groups`, `listGroups` | Non-deleted groups in ascending ID order. For empty groups `memberIds` is `[]` |
| `POST /api/groups`, `createGroup` | A taken name (case-insensitive) yields 400 `That group name is already taken (names are case-insensitive).`. Unknown members yield 400. Create the group, replace members and return 201 |
| `PATCH /api/groups/:id`, `updateGroup` | Invalid ID yields 400 `Invalid group ID`. Missing group yields 404 `Group not found`. A changed name belonging to another group yields 400 as above. Unknown members yield 400. Save, replace the entire membership if `memberIds` is supplied and return the group |
| `DELETE /api/groups/:id`, `deleteGroup` | Invalid ID yields 400 `Invalid group ID`. Missing group yields 404 `Group not found`. Then read SSO settings. While enabled, a group in `defaultGroupIds` yields 409 `Users who sign in through single sign-on join this group. Remove it from default groups in Site settings first.` Otherwise delete rules with the group as principal first, then soft-delete the group (also removing memberships) and return `{"ok":true}` |
| `PUT` and `DELETE /api/groups/:id/members/:userId`, `setGroupMember(included)` | Either invalid ID yields 400 `Invalid group or user ID`. Missing group yields 404 `Group not found`. Missing user yields 404 `User not found`. Add or remove the member and return `{"ok":true}` even on repeat operations |

On creation, validate an omitted `memberIds` as an empty array and still call `replaceMembers`. On update, replace members only when the field appears. No transaction spans the steps. If member replacement fails, the group has already been saved. If soft deletion fails, the principal's rules have already been deleted.
