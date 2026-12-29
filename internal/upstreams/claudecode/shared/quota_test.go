package shared

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func quotaSnapshotForTest() *j.Object {
	return j.NewObject(
		j.M("status", "rejected"), j.M("reset", "2027-01-15T09:00:00.000Z"),
		j.M("fallbackAvailable", true), j.M("fallbackPercentage", j.Float(0.5)),
		j.M("representativeClaim", "c"),
		j.M("overage", j.NewObject(j.M("status", "allowed"), j.M("reset", "2027-01-15T10:00:00.000Z"), j.M("utilization", j.Float(0.1)), j.M("disabledReason", "x"))),
		j.M("fiveHour", j.NewObject(j.M("status", "allowed"), j.M("reset", "2027-01-15T10:00:00.000Z"), j.M("utilization", j.Float(0.1)))),
		j.M("sevenDay", j.NewObject(j.M("status", "allowed"), j.M("reset", "2027-01-15T10:00:00.000Z"), j.M("utilization", j.Float(0.1)), j.M("surpassedThreshold", true))),
		j.M("raw", j.NewObject()),
	)
}

func TestAssertQuotaSnapshotRawNumbers(t *testing.T) {
	raw, err := j.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("fallbackPercentage", func(t *testing.T) {
		q := quotaSnapshotForTest()
		q.Set("fallbackPercentage", raw)
		if err := AssertQuotaSnapshot(q, "q"); err == nil || err.Error() != "q.fallbackPercentage must be number or null" {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("root", func(t *testing.T) {
		if err := AssertQuotaSnapshot(raw, "q"); err == nil || err.Error() != "q.status must be a string or null" {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("window", func(t *testing.T) {
		q := quotaSnapshotForTest()
		q.Set("fiveHour", raw)
		if err := AssertQuotaSnapshot(q, "q"); err == nil || err.Error() != "q.fiveHour.status must be a string or null" {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("raw field", func(t *testing.T) {
		q := quotaSnapshotForTest()
		q.Set("raw", raw)
		if err := AssertQuotaSnapshot(q, "q"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
