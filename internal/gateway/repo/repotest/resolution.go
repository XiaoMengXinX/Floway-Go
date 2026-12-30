// Package repotest adapts repository queries for in-memory scenario drivers.
package repotest

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// ResolutionIDs returns the input IDs from the requested rows of Resolve.
// Inspect the SQL because a model ID can itself be valid JSON.
func ResolutionIDs(query, input string) ([]string, error) {
	if strings.Contains(query, "m.model_id = (SELECT ?1)") {
		return []string{input}, nil
	}
	v, err := jsonx.Parse(input)
	if err != nil {
		return nil, err
	}
	rows := v.(*jsonx.Array)
	ids := make([]string, rows.Len())
	for i, row := range rows.All() {
		ids[i] = row.(*jsonx.Array).At(0).(string)
	}
	return ids, nil
}
