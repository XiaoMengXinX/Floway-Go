package app

import (
	"context"
	"weak"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type contributionDefaults struct{}

func (contributionDefaults) InspectUsage(context.Context, []plugins.ManifestEntry, plugins.Repository) (map[string]*jsonx.Array, error) {
	return nil, nil
}

func (contributionDefaults) ValidateUpdate(*jsonx.Object, *jsonx.Array) (plugins.UpdateValidationResult, error) {
	return plugins.UpdateValidationResult{OK: true}, nil
}

func (contributionDefaults) CommitChanges() error { return nil }

// A registered hook may capture the entire JS setup context. The Go manager
// owns the session while staging it; a callback retained by JS must not keep
// the session and all its JS hooks alive after staging.
func sessionCallback[S, A any](session *S, register func(*S, A)) func(A) {
	ref := weak.Make(session)
	return func(args A) {
		if s := ref.Value(); s != nil {
			register(s, args)
		}
	}
}
