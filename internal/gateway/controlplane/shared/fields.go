package shared

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func IsRecord(value jsonx.Value) bool { return jsonx.IsObject(value) }

func stringField(value jsonx.Value, field string, fail func(string, string) error) (string, error) {
	s, ok := value.(string)
	if !ok {
		return "", fail(field, "a string")
	}
	return s, nil
}

func NonEmptyStringField(value jsonx.Value, field string, fail func(string, string) error) (string, error) {
	s, err := stringField(value, field, fail)
	if err != nil {
		return "", err
	}
	s = jsonx.Trim(s)
	if s == "" {
		return "", fail(field, "a non-empty string")
	}
	return s, nil
}

func NextSortOrder(existing []float64) float64 {
	highest := -1.0
	for _, order := range existing {
		highest = max(highest, order)
	}
	return highest + 1
}

// ParseID returns zero for an invalid path parameter.
func ParseID(raw string) int64 {
	n := zodx.ToNumber(raw)
	if n < 1 || math.Trunc(n) != n || math.IsInf(n, 1) {
		return 0
	}
	return int64(n)
}

func IDs(body *jsonx.Object, field string) []int64 {
	values, ok := body.Array(field)
	if !ok {
		return nil
	}
	ids := make([]int64, values.Len())
	for i, v := range values.All() {
		ids[i], _ = jsonx.ReadSafeInteger(v)
	}
	return ids
}

func UnknownIDsError(ids []int64, known map[int64]bool, kind string) string {
	var unknown []string
	for _, id := range ids {
		if !known[id] {
			unknown = append(unknown, strconv.FormatInt(id, 10))
		}
	}
	if len(unknown) == 0 {
		return ""
	}
	return fmt.Sprintf("Unknown %s ids: %s", kind, strings.Join(unknown, ", "))
}

func OwnedKeyForUser(ctx context.Context, db *repo.Repo, id string) (*repo.APIKey, error) {
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return nil, err
	}
	key, err := db.APIKeys.GetByID(ctx, id)
	if err != nil || key == nil || key.UserID != user.ID {
		return nil, err
	}
	return key, nil
}

func ParseUpstreamIDsValue(raw jsonx.Value) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	arr, ok := raw.(*jsonx.Array)
	if !ok {
		return nil, fmt.Errorf("upstream_ids must be null or an array of upstream ids")
	}
	ids := make([]string, arr.Len())
	seen := make(map[string]bool, len(ids))
	for i, v := range arr.All() {
		id, ok := v.(string)
		if !ok || id == "" {
			return nil, fmt.Errorf("upstream_ids must be non-empty strings")
		}
		if seen[id] {
			return nil, fmt.Errorf("upstream_ids contains duplicate id %s", id)
		}
		seen[id] = true
		ids[i] = id
	}
	return ids, nil
}

func LoadKnownUpstreamIDs(ctx context.Context, db *repo.Repo) (map[string]bool, error) {
	ids, err := db.Upstreams.ListIDs(ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(ids))
	for _, id := range ids {
		known[id] = true
	}
	return known, nil
}

func UnknownUpstreamIDsError(ids []string, known map[string]bool) string {
	var unknown []string
	for _, id := range ids {
		if !known[id] {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) == 0 {
		return ""
	}
	return "Unknown upstream(s): " + strings.Join(unknown, ", ")
}

func PruneUnknownUpstreamIDs(ids []string, known map[string]bool) []string {
	if ids == nil {
		return nil
	}
	result := make([]string, 0, len(ids))
	for _, id := range ids {
		if known[id] {
			result = append(result, id)
		}
	}
	return result
}
