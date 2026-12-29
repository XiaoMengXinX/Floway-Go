package repo

import (
	"reflect"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func runConstant(c *testvec.Case) {
	values := map[string]any{
		"SPILLED_FILE_STAGE_GRACE_MS":             SpilledFileStageGraceMS,
		"SEED_ADMIN_USER_ID":                      SeedAdminUserID,
		"UPSTREAM_STATE_WRITE_ATTEMPTS":           upstreamStateWriteAttempts,
		"UPSTREAM_METRICS_INTERVAL_MS":            UpstreamMetricsIntervalMS,
		"BLOB_SPILL_THRESHOLD_BYTES":              blobSpillThresholdBytes,
		"OPENAI_RESPONSES_REFRESH_GRANULARITY_MS": OpenAIResponsesRefreshGranularityMS,
		"TTFT_UPPER_EDGES_MS":                     ttftUpperEdgesMS, "TPOT_UPPER_EDGES_US": tpotUpperEdgesUS,
	}
	c.Check(values[symbol(c)], nil)
}

func runMonitoring(c *testvec.Case) {
	switch symbol(c) {
	case "bucketForTtftMs", "bucketForTpotUs":
		fn := BucketForTTFTMS
		if symbol(c) == "bucketForTpotUs" {
			fn = BucketForTPOTUS
		}
		b, err := fn(num(c, 0))
		c.Check(jsonForm(reflect.ValueOf(b)), err)
	case "overviewBucketKey":
		c.Check(convertArg[OverviewBucket](c.Arg(0)).Key(testvec.Arg[string](c, 1)))
	case "overviewBucketId":
		c.Check(convertArg[OverviewBucket](c.Arg(0)).ID(testvec.Arg[string](c, 1)))
	case "overviewBucketBinds":
		c.Check(convertArg[OverviewBucket](c.Arg(0)).binds())
	default:
		c.Fatal(symbol(c))
	}
}

func bucketForHour(_ *testvec.Decoder, m *jsonx.Object) (any, error) {
	spec, _ := m.Object("$bucketForHour")
	return func(hour string) (string, error) {
		if constant, ok := spec.String("const"); ok {
			return constant, nil
		}
		n, _ := spec.Number("prefix")
		return jsonx.Slice(hour, 0, int(n.Float64())), nil
	}, nil
}
