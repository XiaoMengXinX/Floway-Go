package core

import (
	"context"
	"regexp"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	translate "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// HeaderMatcher selects headers by their lower-case name.
type HeaderMatcher func(name string) bool

// HeaderNames matches names regardless of case.
func HeaderNames(names ...string) HeaderMatcher {
	lower := make([]string, len(names))
	for i, name := range names {
		lower[i] = translate.LowerCase(name)
	}
	return func(name string) bool { return slices.Contains(lower, name) }
}

// HeadersMatching matches the lower-case form of names.
func HeadersMatching(pattern *regexp.Regexp) HeaderMatcher { return pattern.MatchString }

// NewFilterInboundHeadersStage returns a stage that passes the headers of the
// client that any of allow matches on to the upstream. name may be empty.
func NewFilterInboundHeadersStage(name string, allow ...HeaderMatcher) *pipeline.Step {
	return pipeline.MustStep(filterDef(name, allow...))
}

// NewNamedFilterInboundHeadersStage uses name verbatim, including the empty string.
func NewNamedFilterInboundHeadersStage(name string, allow ...HeaderMatcher) *pipeline.Step {
	return pipeline.MustStep(namedFilterDef(name, allow...))
}

func filterDef(name string, allow ...HeaderMatcher) pipeline.StepDef {
	if name == "" {
		name = "upstream:filter-inbound-headers"
	}
	return namedFilterDef(name, allow...)
}

func namedFilterDef(name string, allow ...HeaderMatcher) pipeline.StepDef {
	return pipeline.StepDef{
		Name: name,
		Request: pipeline.Edge{
			Needs:    pipeline.Spec{InboundHTTPHeaders.Required()},
			Provides: pipeline.Spec{OutboundHTTPHeaders.Required()},
			Consumes: pipeline.Keys{InboundHTTPHeaders},
		},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			headers := InboundHTTPHeaders.Get(req).Filter(func(header pipeline.Header) bool {
				lower := translate.LowerCase(header.Name)
				return slices.ContainsFunc(allow, func(matches HeaderMatcher) bool { return matches(lower) })
			})
			return scope.Next(req.Without(InboundHTTPHeaders).With(OutboundHTTPHeaders.Of(headers))).Wait()
		},
	}
}
