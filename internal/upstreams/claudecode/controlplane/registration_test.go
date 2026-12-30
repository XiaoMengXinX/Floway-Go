package controlplane

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func claudeCodeRecordForTest(quotaSnapshot, usageProbeSnapshot any) *s.UpstreamRecord {
	config := j.NewObject(j.M("accounts", j.NewArray(j.NewObject(
		j.M("email", "a@b.com"), j.M("accountUuid", "acc"), j.M("organizationUuid", "org"),
		j.M("subscriptionType", "max"), j.M("rateLimitTier", "tier"),
	))))
	state := j.NewObject(j.M("accounts", j.NewArray(j.NewObject(
		j.M("accountUuid", "acc"), j.M("tokenKind", "oauth"), j.M("refreshToken", "secret"),
		j.M("state", "active"), j.M("stateUpdatedAt", "2026-01-01T00:00:00Z"),
		j.M("accessToken", nil), j.M("quotaSnapshot", quotaSnapshot), j.M("usageProbeSnapshot", usageProbeSnapshot),
	))))
	return &s.UpstreamRecord{ID: "up_c", Kind: cc.Kind, Name: "C", Enabled: true, Config: config, State: state}
}

func validQuotaSnapshotForTest() (*j.Object, *j.Object) {
	data := j.NewObject(
		j.M("status", nil), j.M("reset", nil), j.M("fallbackAvailable", nil),
		j.M("fallbackPercentage", nil), j.M("representativeClaim", nil),
		j.M("overage", nil), j.M("fiveHour", nil), j.M("sevenDay", nil), j.M("raw", j.NewObject()),
	)
	return j.NewObject(j.M("fetchedAt", j.Int(1)), j.M("data", data)), data
}

func TestSerializeRedactedClonesSnapshots(t *testing.T) {
	quota, quotaData := validQuotaSnapshotForTest()
	usageData := j.NewObject(j.M("a", j.Int(1)))
	usage := j.NewObject(j.M("fetchedAt", j.Int(1)), j.M("data", usageData))
	out, err := Registration.SerializeRedacted(j.NewObject(), claudeCodeRecordForTest(quota, usage), nil)
	if err != nil {
		t.Fatal(err)
	}
	account := out.(*j.Object).Field("state").(*j.Object).Field("accounts").(*j.Array).At(0).(*j.Object)
	gotQuota := account.Field("quotaSnapshot")
	if gotQuota == quota {
		t.Fatal("quotaSnapshot was not cloned")
	}
	if gotQuota.(*j.Object).Field("data").(*j.Object) == quotaData {
		t.Fatal("quotaSnapshot nested object was not cloned")
	}
	gotUsage := account.Field("usageProbeSnapshot")
	if gotUsage == usage {
		t.Fatal("usageProbeSnapshot was not cloned")
	}
	gotUsageData := gotUsage.(*j.Object).Field("data")
	if gotUsageData == usageData {
		t.Fatal("usageProbeSnapshot nested object was not cloned")
	}
	if gotUsageData.(*j.Object).Field("a") != j.Int(1) {
		t.Fatal("usageProbeSnapshot data changed")
	}
}

func TestSerializeRedactedSnapshotRawNumberThrowsDataCloneError(t *testing.T) {
	raw, err := j.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}
	quota, quotaData := validQuotaSnapshotForTest()
	quotaData.Set("raw", raw)
	usage := j.NewObject(j.M("fetchedAt", j.Int(1)), j.M("data", j.NewObject()))
	record := claudeCodeRecordForTest(quota, usage)
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_, _ = Registration.SerializeRedacted(j.NewObject(), record, nil)
	}()
	failure, ok := recovered.(error)
	if !ok {
		t.Fatalf("recovered %#v, want DataCloneError", recovered)
	}
	named, ok := failure.(interface{ ErrorName() string })
	if !ok || named.ErrorName() != "DataCloneError" {
		t.Fatalf("recovered %v, want DataCloneError", failure)
	}
}
