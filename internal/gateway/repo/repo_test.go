package repo

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// customCalls are the calls whose Go form differs by more than types.
var customCalls = map[string]customCall{
	"users.save": func(ctx context.Context, s *scenario, args []any) (any, error) {
		user := convertArg[User](args[0])
		if len(args) > 1 && args[1] != jsonx.Undefined {
			return jsonx.Undefined, s.repo.Users.SaveWithGroups(ctx, &user, convertArg[[]int64](args[1]))
		}
		return jsonx.Undefined, s.repo.Users.Save(ctx, &user)
	},
	"proxies.patch": func(ctx context.Context, s *scenario, args []any) (any, error) {
		proxy, urlChanged, err := s.repo.Proxies.Patch(ctx, args[0].(string), convertArg[ProxyPatch](args[1]))
		if proxy == nil {
			return nil, err
		}
		return struct {
			Record     *Proxy
			UrlChanged bool
		}{proxy, urlChanged}, err
	},
	"upstreams.saveState": func(ctx context.Context, s *scenario, args []any) (any, error) {
		return jsonx.Undefined, s.repo.Upstreams.SaveState(ctx, args[0].(string), s.mutator(args[1].(*jsonx.Array)))
	},
	"upstreamModels.listByUpstream": func(ctx context.Context, s *scenario, args []any) (any, error) {
		var source string
		if len(args) > 1 {
			source, _ = args[1].(*jsonx.Object).String("source")
		}
		return s.repo.UpstreamModels.ListByUpstream(ctx, args[0].(string), ModelSource(source))
	},
	"upstreamMetrics.record": func(ctx context.Context, s *scenario, args []any) (any, error) {
		record := convertArg[contracts.UpstreamMetricRecord](args[0])
		return jsonx.Undefined, s.repo.UpstreamMetrics.Record(ctx, record.UpstreamID, record.MetricSample)
	},
	"agentSetup.renewLease": func(ctx context.Context, s *scenario, args []any) (any, error) {
		type lease struct {
			UserID    int64
			Token     string
			ExpiresAt int64
		}
		l := convertArg[lease](args[0])
		return s.repo.AgentSetup.RenewLeaseRecord(ctx, l.UserID, l.Token, l.ExpiresAt)
	},
}

// mutator performs mutations one after the other and then the last one again.
func (s *scenario) mutator(mutations *jsonx.Array) func(jsonx.Value, int64) (jsonx.Value, error) {
	return func(current jsonx.Value, version int64) (jsonx.Value, error) {
		mutation := mutations.At(min(len(s.mutations), mutations.Len()-1)).(*jsonx.Object)
		s.mutations = append(s.mutations, mutatorCall{current, version})
		queries, _ := mutation.Array("sql")
		for _, query := range queries.All() {
			s.exec(query.(string))
		}
		if thrown, ok := mutation.Get("throws"); ok {
			message, _ := thrown.(string)
			return nil, errors.New(message)
		}
		return s.Decode(mutation.Field("return")), nil
	}
}

func convertArg[T any](value any) T {
	return goForm(value, reflect.TypeFor[T]()).Interface().(T)
}

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{"monitoring": runMonitoring, "constants": runConstant, "payload": runPayload, "hash": runHash, "identity": runIdentity, "codecs": runCodec}
	for _, name := range []string{
		"SqlWebSearchUsageRepo",
		"SqlPerformanceRepo",
		"SqlUsageRepo",
		"SqlUpstreamResponsesStateRepo",
		"SqlOpenAIResponsesSnapshotsRepo",
		"SqlOpenAIResponsesItemsRepo",
		"SqlSpilledFilesRepo",
		"SqlExpirationSweepsRepo",
		"SqlAccessRecordsRepo", "SqlAgentSetupRepo", "SqlApiKeyRepo", "SqlClientSettingsRepo", "SqlGroupsRepo", "SqlModelAliasesRepo",
		"SqlPluginsRepo", "SqlProxyBackoffRepo", "SqlProxyRepo", "SqlRepo", "SqlScheduledMaintenanceRepo", "SqlSessionsRepo",
		"SqlSiteSettingsRepo", "SqlUpstreamMetricsRepo", "SqlUpstreamModelsRepo", "SqlUpstreamRepo", "SqlUserPreferencesRepo", "SqlUsersRepo", "SqlWebSearchConfigRepo",
	} {
		handlers[name] = runScenario
	}
	testvec.RunWith(t, testvec.Options{Markers: scenarioMarkers, Parallel: true}, handlers)
}
