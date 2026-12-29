package geminigeneratecontent

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestSearchConfigPreservesPublishedAfterAcrossTools(t *testing.T) {
	tools := j.NewArray(
		j.NewObject(j.M("googleSearch", j.NewObject(j.M("timeRangeFilter", j.NewObject(j.M("startTime", "2025-01-01T00:00:00Z")))))),
		j.NewObject(j.M("googleSearch", j.NewObject(j.M("timeRangeFilter", j.NewObject(j.M("endTime", "2025-01-02T00:00:00Z")))))),
	)
	_, options, message := searchConfig(tools, j.NewObject())
	if message != "" {
		t.Fatalf("unexpected message: %s", message)
	}
	if got := str(options, "publishedAfter"); got != "2025-01-01T00:00:00Z" {
		t.Errorf("publishedAfter = %q", got)
	}
	if got := str(options, "publishedBefore"); got != "2025-01-02T00:00:00Z" {
		t.Errorf("publishedBefore = %q", got)
	}
}

func TestUsageMetadataNullIsRejected(t *testing.T) {
	var a usageAccumulator
	err := a.Observe(j.NewObject(j.M("usageMetadata", nil)))
	if err == nil || err.Error() != "Cannot read properties of null (reading 'promptTokenCount')" {
		t.Fatalf("got %v", err)
	}
}
