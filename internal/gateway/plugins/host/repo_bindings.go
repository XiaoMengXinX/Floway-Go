package host

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func repoSortedMap[K cmp.Ordered, V any](m map[K]V) mapEntries {
	return repoMap(slices.Sorted(maps.Keys(m)), m)
}

func repoInstance(db *repo.Repo) *jsonx.Object {
	return object("stores", stores(db), "readUserDirectory", repoMethod(db.ReadUserDirectory), "restoreUsers", repoMethod(db.RestoreUsers))
}

// Only the bound methods listed here cross the plugin boundary.
func bindStore(store any, methods ...any) repoStore {
	out := jsonx.NewObject()
	for i := 0; i < len(methods); i += 2 {
		name, fn := methods[i].(string), methods[i+1]
		if _, ok := fn.(asyncCallback); !ok {
			fn = repoMethod(fn)
		}
		out.Set(name, fn)
	}
	return repoStore{store, out}
}

func stores(db *repo.Repo) *jsonx.Object {
	web, perf, usage := db.WebSearchUsage, db.Performance, db.Usage
	state, snapshots, items := db.UpstreamResponsesState, db.OpenAIResponsesSnapshots, db.OpenAIResponsesItems
	sweeps, maintenance := db.ExpirationSweeps, db.ScheduledMaintenance
	ids, prefs, groups, access := db.ExternalIdentities, db.UserPreferences, db.Groups, db.AccessRecords
	sessions, keys, clients, search := db.Sessions, db.APIKeys, db.ClientSettings, db.WebSearchConfig
	proxies, backoffs, aliases := db.Proxies, db.ProxyBackoffs, db.ModelAliases
	setup, plugins, users := db.AgentSetup, db.Plugins, db.Users
	save, saveWithGroups := repoMethod(users.Save), repoMethod(users.SaveWithGroups)
	return object(
		"webSearchUsage", bindStore(web, "record", web.Record, "set", web.Set, "listAll", web.ListAll, "query", web.Query, "deleteAll", web.DeleteAll),
		"performance", bindStore(perf, "recordSample", perf.RecordSample, "recordZeroOutputError", perf.RecordZeroOutputError, "recordNeutral", perf.RecordNeutral,
			"set", perf.Set, "listAll", perf.ListAll, "queryOverview", perf.QueryOverview, "querySlices", perf.QuerySlices, "deleteAll", perf.DeleteAll),
		"usage", bindStore(usage, "record", usage.Record, "set", usage.Set, "listAll", usage.ListAll, "query", usage.Query, "queryOverview", usage.QueryOverview, "deleteAll", usage.DeleteAll),
		"upstreamResponsesState", bindStore(state, "lookupLongestPrefix", state.LookupLongestPrefix, "upsert", state.Upsert, "deleteAncestors", state.DeleteAncestors, "deleteExpiredBatch", state.DeleteExpiredBatch),
		"openaiResponsesSnapshots", bindStore(snapshots, "lookup", repoWithCutoff(snapshots.Lookup), "insert", snapshots.Insert, "deleteExpiredBatch", snapshots.DeleteExpiredBatch,
			"findOldestRefreshedAt", snapshots.FindOldestRefreshedAt, "deleteAll", snapshots.DeleteAll),
		"openaiResponsesItems", bindStore(items, "lookupMany", repoWithCutoff(items.LookupMany), "lookupManyByItemHash", repoWithCutoff(items.LookupManyByItemHash),
			"insertMany", asyncCallback(func(ctx context.Context, a []any) (any, error) {
				cutoff, err := responseCutoff(a[1])
				if err != nil {
					return nil, err
				}
				rows := asArray(a[0])
				input := make([]repo.StoredOpenAIResponsesItem, rows.Len())
				for i, v := range rows.All() {
					input[i] = storedItem(v)
				}
				if len(a) > 2 && a[2] != jsonx.Undefined {
					return jsonx.Undefined, items.InsertMany(ctx, input, cutoff, repoFiles{jsBlobStore{asObject(a[2])}})
				}
				return jsonx.Undefined, items.InsertMany(ctx, input, cutoff)
			}), "refreshMany", repoWithCutoff(items.RefreshMany), "deleteExpiredBatch", items.DeleteExpiredBatch, "findOldestRefreshedAt", items.FindOldestRefreshedAt, "deleteAll", items.DeleteAll),
		"spilledFiles", spilledFiles(db.SpilledFiles),
		"expirationSweeps", bindStore(sweeps, "schedule", sweeps.Schedule, "claim", sweeps.Claim, "complete", sweeps.Complete, "backfillCleanupTracking", sweeps.BackfillCleanupTracking),
		"passkeys", passkeys(db.Passkeys), "passkeyChallenges", passkeyChallenges(db.PasskeyChallenges),
		"singleSignOn", singleSignOn(db.SingleSignOn),
		"externalIdentities", bindStore(ids, "listAll", ids.ListAll, "find", ids.Find, "getByUserId", repoMatch(ids.GetByUserID, nil), "listRemovedUsers", ids.ListRemovedUsers,
			"updateSnapshot", ids.UpdateSnapshot, "releaseRemoved", repoMatch(ids.ReleaseRemoved, false), "provisionUser", ids.ProvisionUser),
		"users", bindStore(users, "list", users.List, "listIncludingDeleted", users.ListIncludingDeleted, "getById", repoMatch(users.GetByID, nil),
			"findByUsername", users.FindByUsername, "findByEmail", users.FindByEmail, "createNewUser", users.CreateNewUser, "softDelete", repoMatch(users.SoftDelete, false),
			"save", asyncCallback(func(ctx context.Context, a []any) (any, error) {
				if len(a) > 1 && a[1] != jsonx.Undefined {
					return saveWithGroups(ctx, a)
				}
				return save(ctx, a)
			})),
		"userPreferences", bindStore(prefs, "get", repoMatch(prefs.Get, contracts.DefaultUserPreferences()), "save", prefs.Save, "listAll", prefs.ListAll, "deleteAll", prefs.DeleteAll),
		"groups", bindStore(groups, "list", groups.List, "listIncludingDeleted", groups.ListIncludingDeleted, "getById", repoMatch(groups.GetByID, nil), "findByName", groups.FindByName,
			"create", groups.Create, "save", groups.Save, "restore", groups.Restore, "softDelete", repoMatch(groups.SoftDelete, false),
			"listMemberships", asyncCallback(func(ctx context.Context, _ []any) (any, error) {
				m, err := groups.ListMemberships(ctx)
				return repoSortedMap(m), err
			}), "setMember", func(ctx context.Context, groupID, userID any, included bool) error {
				group, groupOK := jsonx.ReadSafeInteger(groupID)
				user, userOK := jsonx.ReadSafeInteger(userID)
				if !groupOK || !userOK {
					return nil
				}
				return groups.SetMember(ctx, group, user, included)
			}, "replaceUserGroups", groups.ReplaceUserGroups, "listMemberIds", repoMatch(groups.ListMemberIDs, []int64{}),
			"listIdsByUserId", repoMatch(groups.ListIDsByUserID, []int64{}), "listIdsByUserIds", repoListGroupIDs(groups),
			"replaceMembers", groups.ReplaceMembers, "deleteMembershipsByUserId", repoMatch(groups.DeleteMembershipsByUserID, 0), "deleteAll", groups.DeleteAll),
		"accessRecords", repoAccessRecords(access),
		"sessions", bindStore(sessions, "getByIdAndTouch", sessions.GetByIDAndTouch, "create", sessions.Create, "deleteById", sessions.DeleteByID,
			"deleteByUserId", repoMatch(sessions.DeleteByUserID, 0), "deleteByUserIdExcept", repoMatch(sessions.DeleteByUserIDExcept, 0), "deleteExpired", sessions.DeleteExpired),
		"apiKeys", bindStore(keys, "list", keys.List, "listIncludingDeleted", keys.ListIncludingDeleted, "listByUserId", repoMatch(keys.ListByUserID, []*repo.APIKey{}), "listByUserIdIncludingDeleted", repoMatch(keys.ListByUserIDIncludingDeleted, []*repo.APIKey{}),
			"findByRawKey", keys.FindByRawKey, "getById", keys.GetByID, "save", keys.Save, "update", keys.Update, "setLastUsedAt", keys.SetLastUsedAt,
			"softDelete", keys.SoftDelete, "softDeleteByUserId", repoMatch(keys.SoftDeleteByUserID, 0), "deleteAll", keys.DeleteAll),
		"siteSettings", siteSettings(db.SiteSettings),
		"clientSettings", bindStore(clients, "get", clients.Get, "getEffectiveLayers", clients.GetEffectiveLayers, "listByScope", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			m, err := clients.ListByScope(ctx, contracts.SettingsScope(str(a[0])), stringsOf(asArray(a[1])))
			return repoSortedMap(m), err
		}), "save", clients.Save, "listAll", clients.ListAll, "deleteAll", clients.DeleteAll),
		"webSearchConfig", bindStore(search, "get", search.Get, "save", search.Save),
		"proxies", bindStore(proxies, "list", proxies.List, "getById", proxies.GetByID, "insert", proxies.Insert, "patch", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			patch := asObject(a[1])
			var change repo.ProxyPatch
			if name, ok := patch.String("name"); ok {
				change.Name = repo.Some(name)
			}
			if url, ok := patch.String("url"); ok {
				change.URL = repo.Some(url)
			}
			if patch.Has("dialTimeoutSeconds") {
				change.DialTimeoutSeconds = repo.Some(numberField(patch, "dialTimeoutSeconds"))
			}
			p, changed, err := proxies.Patch(ctx, str(a[0]), change)
			if p == nil {
				return nil, err
			}
			return object("record", repoValue(p), "urlChanged", changed), err
		}), "save", proxies.Save, "delete", proxies.Delete, "deleteAll", proxies.DeleteAll, "findUpstreamsReferencing", proxies.FindUpstreamsReferencing),
		"proxyBackoffs", bindStore(backoffs, "recordDialFailure", backoffs.RecordDialFailure, "recordDialSuccess", backoffs.RecordDialSuccess,
			"listForUpstream", backoffs.ListForUpstream, "listForProxy", backoffs.ListForProxy, "listAll", backoffs.ListAll, "resetForProxy", backoffs.ResetForProxy, "reset", backoffs.Reset),
		"modelAliases", bindStore(aliases, "list", aliases.List, "getById", aliases.GetByID, "getByName", aliases.GetByName, "insert", aliases.Insert, "update", aliases.Update, "delete", aliases.Delete, "deleteAll", aliases.DeleteAll),
		"scheduledMaintenance", bindStore(maintenance, "tryClaim", maintenance.TryClaim, "renew", maintenance.Renew, "release", maintenance.Release),
		"agentSetup", bindStore(setup, "findByToken", setup.FindByToken, "latestByUserId", repoMatch(setup.LatestByUserID, nil), "insertForUser", setup.InsertForUser, "updateConfiguration", repoUpdateConfiguration(setup),
			"renewLease", asyncCallback(func(ctx context.Context, a []any) (any, error) {
				o := asObject(a[0])
				id, ok := jsonx.ReadSafeInteger(o.Field("userId"))
				if !ok {
					return object("status", "missing"), nil
				}
				expires, err := jsonx.RequireSafeInteger(o.Field("expiresAt"), "expiresAt")
				if err != nil {
					return nil, err
				}
				v, err := setup.RenewLeaseRecord(ctx, id, textField(o, "token"), expires)
				return repoValue(v), err
			})),
		"plugins", bindStore(plugins, "list", plugins.List, "getById", plugins.GetByID, "insert", plugins.Insert, "update", plugins.Update,
			"updateEvaluation", plugins.UpdateEvaluation, "setEnabled", plugins.SetEnabled, "deleteById", plugins.DeleteByID),
		"upstreams", repoUpstreams(db.Upstreams), "upstreamModels", repoModels(db.UpstreamModels), "upstreamMetrics", repoMetrics(db.UpstreamMetrics))
}

// Stored refresh times are integral UTC day boundaries. For integer t,
// t >= cutoff and t < cutoff both keep their meaning with ceil(cutoff).
func responseCutoff(v any) (int64, error) {
	n, err := jsonx.RequireFinite(v, "cutoff")
	if err != nil {
		return 0, err
	}
	return jsonx.RequireSafeInteger(jsonx.Float(math.Ceil(n)), "cutoff")
}

func repoWithCutoff(method any) asyncCallback {
	invoke := repoMethod(method)
	return func(ctx context.Context, args []any) (any, error) {
		if len(args) > 2 {
			cutoff, err := responseCutoff(args[2])
			if err != nil {
				return nil, err
			}
			args[2] = cutoff
		}
		return invoke(ctx, args)
	}
}

func repoIntegerIDs(keys *jsonx.Array) []int64 {
	ids := make([]int64, 0, keys.Len())
	for _, key := range keys.All() {
		if id, ok := jsonx.ReadSafeInteger(key); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func repoListGroupIDs(groups *repo.GroupStore) asyncCallback {
	return func(ctx context.Context, a []any) (any, error) {
		keys := asArray(a[0])
		ids := repoIntegerIDs(keys)
		m, err := groups.ListIDsByUserIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		if len(ids) == keys.Len() {
			return repoMap(ids, m), nil
		}
		entries := make(mapEntries, 0, keys.Len())
		for _, key := range keys.All() {
			values := []int64{}
			if id, ok := jsonx.ReadSafeInteger(key); ok {
				values = m[id]
			}
			entries = append(entries, []any{key, repoValue(values)})
		}
		return entries, nil
	}
}

func repoAccessRecords(s *repo.AccessRecordStore) repoStore {
	list := func(ctx context.Context, values *jsonx.Array) ([]*accesscontrol.AccessRecord, error) {
		var principals []accesscontrol.AccessPrincipal
		for _, v := range values.All() {
			o := asObject(v)
			if id, ok := jsonx.ReadSafeInteger(o.Field("id")); ok {
				principals = append(principals, accesscontrol.AccessPrincipal{Kind: accesscontrol.PrincipalKind(textField(o, "kind")), ID: id})
			}
		}
		return s.ListByPrincipals(ctx, principals)
	}
	replace := func(ctx context.Context, key any, input accesscontrol.AccessRecordInput) (*accesscontrol.AccessRecord, error) {
		id, ok := jsonx.ReadSafeInteger(key)
		if !ok {
			return nil, accesscontrol.ValidateAccessRecordInput(input)
		}
		return s.Replace(ctx, id, input)
	}
	reorder := func(ctx context.Context, upstream string, expected *jsonx.Array, ids []int64) ([]*accesscontrol.AccessRecord, error) {
		order := repoIntegerIDs(expected)
		if len(order) != expected.Len() {
			return nil, nil
		}
		return s.ReorderModel(ctx, upstream, order, ids)
	}
	return bindStore(s, "list", s.List, "getById", repoMatch(s.GetByID, nil),
		"listByPrincipal", repoMatch(s.ListByPrincipal, []*accesscontrol.AccessRecord{}, "id"), "listByPrincipals", list,
		"save", s.Save, "replace", replace, "reorderModel", reorder, "delete", repoMatch(s.Delete, false),
		"deleteByPrincipal", repoMatch(s.DeleteByPrincipal, 0, "id"), "deleteAll", s.DeleteAll)
}

func repoUpdateConfiguration(s *repo.AgentSetupStore) asyncCallback {
	update := repoMethod(s.UpdateConfiguration)
	return func(ctx context.Context, a []any) (any, error) {
		o := asObject(a[0])
		id, ok := jsonx.ReadSafeInteger(o.Field("userId"))
		if !ok {
			return object("status", "missing"), nil
		}
		if _, ok := jsonx.ReadSafeInteger(o.Field("expectedRevision")); ok {
			return update(ctx, a)
		}
		current, err := s.FindByToken(ctx, textField(o, "token"))
		if err != nil {
			return nil, err
		}
		if current == nil || current.UserID != id {
			return object("status", "missing"), nil
		}
		return object("status", "revision-conflict", "record", repoValue(current)), nil
	}
}

func repoUpstreams(s *repo.UpstreamStore) repoStore {
	return bindStore(s, "list", repoMethodProjected(s.List, legacyUpstreamRepoValue), "listIds", s.ListIDs, "listMeta", asyncCallback(func(ctx context.Context, _ []any) (any, error) {
		// Native lookups can be handed to the background scheduler. A JS
		// adapter can await a plugin promise and needs caller cancellation.
		if ctx.Value(sqlAdapterKey{}) == nil {
			ctx = context.WithoutCancel(ctx)
		}
		v, err := s.ListMeta(ctx)
		return repoValue(v), err
	}), "getMetaByIds", s.GetMetaByIDs, "getById", repoMethodProjected(s.GetByID, legacyUpstreamRepoValue), "listEnabledModelsCacheRows", s.ListEnabledModelsCacheRows,
		"insert", repoMethodProjected(s.Insert, legacyUpstreamRepoValue), "insertAtEnd", repoMethodProjected(s.InsertAtEnd, legacyUpstreamRepoValue), "replace", matchRepoMethod(repoMethodProjected(s.Replace, legacyUpstreamRepoValue), nil, "previous", "version"), "reorder", s.Reorder, "publishModelsRefresh", repoMatch(s.PublishModelsRefresh, nil, "version"),
		"recordModelsRefreshFailure", repoMatch(s.RecordModelsRefreshFailure, false, "version"), "saveState", saveState(s.SaveState), "delete", s.Delete, "deleteAll", s.DeleteAll)
}

func repoModels(s *repo.UpstreamModelStore) repoStore {
	return bindStore(s, "resolve", repoMethodProjected(s.Resolve, legacyUpstreamRepoValue), "listCatalog", repoMethodProjected(s.ListCatalog, legacyUpstreamRepoValue), "listAddressableIdsForUpstreams", s.ListAddressableIDsForUpstreams,
		"countActiveByUpstream", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			var ids []string
			if len(a) > 0 && a[0] != jsonx.Undefined {
				ids = stringsOf(asArray(a[0]))
			}
			m, err := s.CountActiveByUpstream(ctx, ids)
			return repoSortedMap(m), err
		}), "listByUpstream", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			var source repo.ModelSource
			if len(a) > 1 {
				source = repo.ModelSource(textField(asObject(a[1]), "source"))
			}
			v, err := s.ListByUpstream(ctx, str(a[0]), source)
			if err != nil {
				return nil, err
			}
			return legacyUpstreamRepoValue(v)
		}), "getByKey", repoMethodProjected(s.GetByKey, legacyUpstreamRepoValue), "listManualModels", repoMethodProjected(s.ListManualModels, legacyUpstreamRepoValue), "listManualModelsByUpstreams", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			ids := stringsOf(asArray(a[0]))
			m, err := s.ListManualModelsByUpstreams(ctx, ids)
			if err != nil {
				return nil, err
			}
			for id, models := range m {
				projected, err := legacyManualValues(models)
				if err != nil {
					return nil, err
				}
				m[id] = projected
			}
			return repoMap(ids, m), nil
		}))
}

func repoMetrics(s *repo.UpstreamMetricStore) repoStore {
	write := func(set bool) asyncCallback {
		return func(ctx context.Context, a []any) (any, error) {
			o := asObject(a[0])
			identity, err := shared.NormalizeMetricIdentity(o.Field("name"), o.Field("labels"))
			if err != nil {
				return nil, err
			}
			id := textField(o, "upstreamId")
			sample := shared.MetricSample{MetricIdentity: identity, Timestamp: number(o, "timestamp").Float64(), Value: number(o, "value").Float64()}
			if set {
				return jsonx.Undefined, s.Set(ctx, contracts.UpstreamMetricRecord{UpstreamID: id, MetricSample: sample})
			}
			return jsonx.Undefined, s.Record(ctx, id, sample)
		}
	}
	return bindStore(s, "record", write(false), "set", write(true), "listAll", s.ListAll, "query", s.Query, "deleteAll", s.DeleteAll)
}
