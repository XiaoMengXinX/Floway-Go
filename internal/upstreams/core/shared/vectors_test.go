package shared_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func object(v any) *jsonx.Object {
	o, _ := v.(*jsonx.Object)
	return o
}

// optional maps nil, the absence of an object, to undefined.
func optional(o *jsonx.Object) any {
	if o == nil {
		return jsonx.Undefined
	}
	return o
}

// textOrNull maps "", the absence of a reason, to null.
func textOrNull(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func strs(v any) []string {
	array, _ := v.(*jsonx.Array)
	texts := make([]string, 0, array.Len())
	for _, item := range array.All() {
		texts = append(texts, item.(string))
	}
	return texts
}

func label(c *testvec.Case, i int) string { return testvec.Arg[string](c, i) }

// holdsUndefinedLabel reports whether a metric label vector has a label with
// the value undefined, which the value model cannot hold.
func holdsUndefinedLabel(raw any) bool {
	label, _ := object(raw).Object("a")
	return label.Has("$undefined")
}

func fromTarget(protocol, path string) *jsonx.Object {
	target := jsonx.NewObject(jsonx.M("protocol", protocol))
	if path != "" {
		target.Set("path", path)
	}
	return target
}

func proxyEntries(v any) []shared.ProxyFallbackEntry {
	entries := []shared.ProxyFallbackEntry{}
	for _, raw := range v.(*jsonx.Array).All() {
		entry := shared.ProxyFallbackEntry{}
		entry.ID, _ = object(raw).String("id")
		if colos, ok := object(raw).Array("colos"); ok {
			entry.Colos = strs(colos)
		}
		entries = append(entries, entry)
	}
	return entries
}

func fromProxyEntries(entries []shared.ProxyFallbackEntry) *jsonx.Array {
	array := jsonx.NewArray()
	for _, entry := range entries {
		array.Append(entry.Object())
	}
	return array
}

func fromSpec(spec shared.OptionSpec) *jsonx.Object {
	o := jsonx.NewObject(jsonx.M("kind", string(spec.Kind)))
	if spec.Values != nil {
		o.Set("values", testvec.Normalize(spec.Values))
	}
	if spec.Presets != nil {
		o.Set("presets", testvec.Normalize(spec.Presets))
	}
	if spec.Integer {
		o.Set("integer", true)
	}
	if spec.Min != nil {
		o.Set("min", jsonx.Float(*spec.Min))
	}
	if spec.Max != nil {
		o.Set("max", jsonx.Float(*spec.Max))
	}
	if spec.IntegerRange != nil {
		o.Set("integerRange", jsonx.NewObject(jsonx.M("min", jsonx.Int(int64(spec.IntegerRange.Min))), jsonx.M("max", jsonx.Int(int64(spec.IntegerRange.Max)))))
	}
	if spec.MinLength != nil {
		o.Set("minLength", jsonx.Int(int64(*spec.MinLength)))
	}
	o.Set("group", spec.Group)
	return o
}

func toSpec(o *jsonx.Object) shared.OptionSpec {
	kind, _ := o.String("kind")
	spec := shared.OptionSpec{Kind: shared.OptionKind(kind), Values: strs(o.Field("values")), Presets: strs(o.Field("presets"))}
	spec.Integer, _ = o.Bool("integer")
	number := func(key string) *float64 {
		if n, ok := o.Number(key); ok {
			return new(n.Float64())
		}
		return nil
	}
	length := func(key string) *int {
		if n := number(key); n != nil {
			return new(int(*n))
		}
		return nil
	}
	spec.Min, spec.Max = number("min"), number("max")
	if bounds, ok := o.Object("integerRange"); ok {
		min, _ := jsonx.ReadSafeInteger(bounds.Field("min"))
		max, _ := jsonx.ReadSafeInteger(bounds.Field("max"))
		spec.IntegerRange = &shared.OptionIntegerRange{Min: int(min), Max: int(max)}
	}
	spec.MinLength, spec.MaxLength = length("minLength"), length("maxLength")
	return spec
}

func constant(c *testvec.Case) any {
	switch c.Raw.Field("name") {
	case "CLIENT_PROFILES":
		return shared.ClientProfiles
	case "CLAUDE_CODE_CLIENT_PROFILE_OPTIONS":
		return shared.ClaudeCodeClientProfileOptions
	case "MODEL_KINDS":
		return shared.ModelKinds
	case "GENERATION_ENDPOINT_KEYS":
		return shared.GenerationEndpointKeys
	case "IMAGE_ENDPOINT_KEYS":
		return shared.ImageEndpointKeys
	case "UPSTREAM_HUE_DEGREES":
		return shared.UpstreamHueDegrees
	case "QUOTA_DISPLAYS":
		return shared.QuotaDisplays
	case "upstreamMetricAxisPriority":
		return jsonx.NewObject(
			jsonx.M("subscriptionQuota", jsonx.Int(shared.SubscriptionQuotaPriority)),
			jsonx.M("remainingQuota", jsonx.Int(shared.RemainingQuotaPriority)),
			jsonx.M("includedBalance", jsonx.Int(shared.IncludedBalancePriority)),
			jsonx.M("entitlement", jsonx.Int(shared.EntitlementPriority)),
			jsonx.M("activityCost", jsonx.Int(shared.ActivityCostPriority)),
			jsonx.M("extraUsage", jsonx.Int(shared.ExtraUsagePriority)),
			jsonx.M("purchasedBalance", jsonx.Int(shared.PurchasedBalancePriority)),
			jsonx.M("unknown", jsonx.Int(shared.UnknownPriority)))
	case "MODEL_PREFIX_REGEX":
		return shared.ModelPrefixPattern.String()
	case "MODEL_PREFIX_MAX_LENGTH":
		return shared.ModelPrefixMaxLength
	case "OUTPUT_MODALITY_ORDER":
		return shared.OutputModalityOrder
	case "UPSTREAM_OPTION_GROUPS":
		return shared.UpstreamOptionGroups
	case "UPSTREAM_OPTION_SPECS":
		specs := jsonx.NewObject()
		for _, spec := range shared.UpstreamOptionSpecs {
			specs.Set(spec.ID, fromSpec(spec))
		}
		return specs
	case "UPSTREAM_OPTION_IDS":
		return shared.UpstreamOptionIDs
	case "DIRECT_FETCH_ID":
		return shared.DirectFetchID
	case "DIRECT_CONNECT_ID":
		return shared.DirectConnectID
	case "DIRECT_FALLBACK_IDS":
		return shared.DirectFallbackIDs
	case "UPSTREAM_KIND_PATTERN":
		return shared.UpstreamKindPattern.String()
	}
	c.Fatal("unknown constant")
	return nil
}

func identity(o *jsonx.Object) shared.MetricIdentity {
	name, _ := o.String("name")
	labels, _ := o.Object("labels")
	return shared.MetricIdentity{Name: name, Labels: labels}
}

func fromIdentity(i shared.MetricIdentity) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("name", i.Name), jsonx.M("labels", i.Labels))
}

func samples(v any) []shared.MetricSample {
	var list []shared.MetricSample
	for _, raw := range v.(*jsonx.Array).All() {
		o := object(raw)
		timestamp, _ := o.Number("timestamp")
		value, _ := o.Number("value")
		list = append(list, shared.MetricSample{MetricIdentity: identity(o), Timestamp: timestamp.Float64(), Value: value.Float64()})
	}
	return list
}

func fromSeries(series shared.MetricSeries) *jsonx.Object {
	list := jsonx.NewArray()
	for _, sample := range series.Samples {
		o := fromIdentity(sample.MetricIdentity)
		o.Set("timestamp", jsonx.Float(sample.Timestamp))
		o.Set("value", jsonx.Float(sample.Value))
		list.Append(o)
	}
	return jsonx.NewObject(jsonx.M("identity", fromIdentity(series.Identity)), jsonx.M("samples", list))
}

func toDisplay(o *jsonx.Object) shared.MetricDisplay {
	display := shared.MetricDisplay{LabelValues: object(o.Field("labelValues"))}
	display.Name, _ = o.String("name")
	display.Form, _ = o.String("form")
	if key, ok := o.String("labelKey"); ok {
		display.LabelKey = &key
	}
	priority, _ := o.Number("axisPriority")
	display.AxisPriority = int(priority.Float64())
	for key, target := range map[string]**float64{"windowSeconds": &display.WindowSeconds, "emptyValue": &display.EmptyValue} {
		if number, ok := o.Number(key); ok {
			*target = new(number.Float64())
		}
	}
	return display
}

func fromDisplay(display shared.MetricDisplay) *jsonx.Object {
	return jsonx.NewObject(
		jsonx.M("name", display.Name), jsonx.M("labelKey", testvec.Normalize(display.LabelKey)),
		jsonx.M("labelValues", optional(display.LabelValues)), jsonx.M("unit", display.Unit),
		jsonx.M("axisPriority", jsonx.Int(int64(display.AxisPriority))),
		jsonx.M("windowSeconds", testvec.Normalize(display.WindowSeconds)),
		jsonx.M("emptyValue", testvec.Normalize(display.EmptyValue)), jsonx.M("form", display.Form),
		jsonx.M("toDisplayValue", display.ToDisplayValue))
}

func metricOptions(v any) shared.MetricDisplayOptions {
	quota, _ := object(v).String("quotaDisplay")
	return shared.MetricDisplayOptions{QuotaDisplay: shared.QuotaDisplay(quota)}
}

// function is an expected function, given by samples of its graph.
type function struct{ graph *jsonx.Array }

func (f function) Match(got any) string {
	call, ok := got.(func(float64) float64)
	if !ok {
		return "not a function"
	}
	for _, raw := range f.graph.All() {
		pair := raw.(*jsonx.Array)
		if diff := testvec.Diff(pair.At(1), call(pair.At(0).(jsonx.Number).Float64())); diff != "" {
			return diff
		}
	}
	return ""
}

var markers = testvec.Markers{
	"$fn": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
		graph, _ := marker.Array("$fn")
		return function{graph}, nil
	},
	"$regexp": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
		regexp, _ := marker.Array("$regexp")
		if regexp.Len() != 2 || regexp.At(1) != "" {
			return nil, errors.New("want a source without flags")
		}
		return regexp.At(0), nil
	},
}

func TestVectors(t *testing.T) {
	t.Parallel()
	endpointsTo := func(f func(shared.Endpoints) any) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(f(testvec.Arg[*jsonx.Object](c, 0)), nil) }
	}
	predicate := func(f func(string) bool) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(f(testvec.Arg[string](c, 0)), nil) }
	}
	overrides := func(f func(any) (shared.Options, error)) func(*testvec.Case) {
		return func(c *testvec.Case) {
			got, err := f(c.JSArg(0))
			c.Check(got, err)
		}
	}
	testvec.RunWith(t, testvec.Options{Parallel: true, Markers: markers}, testvec.Handlers{
		"constants": func(c *testvec.Case) {
			c.Check(constant(c), nil)
		},
		"isClientProfile": func(c *testvec.Case) {
			c.Check(shared.IsClientProfile(c.Arg(0)), nil)
		},
		"normalizeDisabledPublicModelIds": func(c *testvec.Case) {
			c.Check(shared.NormalizeDisabledPublicModelIDs(c.Arg(0)))
		},
		"parseDisabledPublicModelIdsWire": func(c *testvec.Case) { c.Check(shared.ParseDisabledPublicModelIDsWire(c.Arg(0))) },
		"parseModelKind": func(c *testvec.Case) {
			name, ok := c.Arg(1).(string)
			if !ok {
				name = "model kind"
			}
			c.Check(shared.ParseModelKind(c.Arg(0), name))
		},
		"hasChatEndpoint":           endpointsTo(func(e shared.Endpoints) any { return shared.HasChatEndpoint(e) }),
		"hasTextGenerationEndpoint": endpointsTo(func(e shared.Endpoints) any { return shared.HasTextGenerationEndpoint(e) }),
		"hasImageEndpoint":          endpointsTo(func(e shared.Endpoints) any { return shared.HasImageEndpoint(e) }),
		"kindForEndpoints":          endpointsTo(func(e shared.Endpoints) any { return shared.KindForEndpoints(e) }),
		"normalizeUpstreamHue":      func(c *testvec.Case) { c.Check(shared.NormalizeUpstreamHue(c.Arg(0))) },

		"normalizeUpstreamMetricIdentity": func(c *testvec.Case) {
			got, err := shared.NormalizeMetricIdentity(c.Arg(0), c.Arg(1))
			if args, _ := c.Raw.Array("args"); holdsUndefinedLabel(args.At(1)) {
				c.Diff("labels", jsonx.NewObject(), got.Labels)
				return
			}
			c.Check(fromIdentity(got), err)
		},
		"upstreamMetricIdentityKey": func(c *testvec.Case) {
			arg := testvec.Arg[*jsonx.Object](c, 0)
			got, err := shared.NormalizeMetricIdentity(arg.Field("name"), arg.Field("labels"))
			if args, _ := c.Raw.Array("args"); holdsUndefinedLabel(object(args.At(0)).Field("labels")) {
				c.Diff("labels", jsonx.NewObject(), got.Labels)
				return
			}
			if err != nil {
				c.CheckError(err)
				return
			}
			c.Check(shared.MetricIdentityKey(got))
		},
		"quotaPercentDisplay": func(c *testvec.Case) {
			got := shared.QuotaPercentDisplay(metricOptions(c.Arg(0)), shared.QuotaDisplay(label(c, 1)), toDisplay(object(c.Arg(2))))
			c.Check(testvec.AnyOrder(fromDisplay(got)), nil)
		},
		"groupUpstreamMetricSamples": func(c *testvec.Case) {
			groups, err := shared.GroupMetricSamples(samples(c.Arg(0)))
			got := jsonx.NewArray()
			for _, group := range groups {
				got.Append(fromSeries(group))
			}
			c.Check(got, err)
		},
		"resolveUpstreamMetricDisplaySeries": checkDisplaySeries,

		"publicModelId": func(c *testvec.Case) { c.Check(shared.PublicModelID(testvec.Arg[*jsonx.Object](c, 0)), nil) },
		"isRecord":      func(c *testvec.Case) { c.Check(shared.IsRecord(c.Arg(0)), nil) },
		"nonEmptyStringField": func(c *testvec.Case) {
			c.Check(shared.NonEmptyStringField(c.Arg(0), label(c, 1)))
		},
		"optionalStringField": func(c *testvec.Case) { c.Check(shared.OptionalStringField(c.Arg(0), label(c, 1))) },
		"endpointsField": func(c *testvec.Case) {
			allowEmpty, _ := object(c.Arg(2)).Bool("allowEmpty")
			c.Check(shared.EndpointsField(c.Arg(0), label(c, 1), allowEmpty))
		},
		"pricingField": func(c *testvec.Case) {
			got, err := shared.PricingField(c.Arg(0), label(c, 1))
			c.Check(optional(got), err)
		},
		"generationField": func(c *testvec.Case) {
			got, err := shared.GenerationField(c.Arg(0), label(c, 1))
			c.Check(optional(got), err)
		},
		"opaqueBlobCompatibilityScopeField": func(c *testvec.Case) {
			got, err := shared.OpaqueBlobScopeField(c.Arg(0), label(c, 1))
			c.Check(optional(got), err)
		},
		"modelsField": func(c *testvec.Case) { c.Check(shared.ModelsField(c.Arg(0), label(c, 1))) },
		"normalizeModelPrefix": func(c *testvec.Case) {
			got, err := shared.NormalizeModelPrefix(c.Arg(0))
			if got == nil {
				c.Check(nil, err)
				return
			}
			c.Check(got.Object(), err)
		},

		"materializeOpaqueBlobCompatibilityIdentity": func(c *testvec.Case) {
			c.Check(shared.MaterializeOpaqueBlobIdentity(object(c.Arg(0)), label(c, 1), label(c, 2)), nil)
		},
		"requireDecisionTarget": func(c *testvec.Case) {
			got, err := shared.RequireDecisionTarget(object(c.Arg(0)))
			c.Check(fromTarget(string(got.Protocol), got.Path), err)
		},
		"requireRerankTarget": func(c *testvec.Case) {
			got, err := shared.RequireRerankTarget(object(c.Arg(0)))
			c.Check(fromTarget(string(got.Protocol), got.Path), err)
		},
		"defaultOutputModalitiesForEndpoints": endpointsTo(func(e shared.Endpoints) any { return shared.DefaultOutputModalities(e) }),
		"outputModalityConstraintsForEndpoints": endpointsTo(func(e shared.Endpoints) any {
			required, forbidden := shared.OutputModalityConstraints(e)
			return jsonx.NewObject(jsonx.M("required", testvec.Normalize(required)), jsonx.M("forbidden", testvec.Normalize(forbidden)))
		}),
		"validateOutputModalitiesForEndpoints": func(c *testvec.Case) {
			c.Check(textOrNull(shared.ValidateOutputModalities(object(c.Arg(0)), strs(c.Arg(1)))), nil)
		},
		"reconcileGenerationForEndpoints": func(c *testvec.Case) {
			c.Check(optional(shared.ReconcileGeneration(object(c.Arg(0)), object(c.Arg(1)))), nil)
		},
		"effectiveOutputModalities": endpointsTo(func(m shared.Model) any { return shared.EffectiveOutputModalities(m) }),
		"modelSupportsTextOutput":   endpointsTo(func(m shared.Model) any { return shared.SupportsTextOutput(m) }),
		"modelSupportsImageOutput":  endpointsTo(func(m shared.Model) any { return shared.SupportsImageOutput(m) }),
		"modelSupportsTextChat":     endpointsTo(func(m shared.Model) any { return shared.SupportsTextChat(m) }),

		"isKnownUpstreamOptionId": predicate(shared.IsKnownUpstreamOptionID),
		"describeOptionValueError": func(c *testvec.Case) {
			c.Check(textOrNull(shared.DescribeOptionValueError(toSpec(object(c.JSArg(0))), c.JSArg(1))), nil)
		},
		"validateOptionOverridesRecord": overrides(func(v any) (shared.Options, error) {
			return shared.ValidateOptionOverridesRecord(v, shared.OptionOverrideMessages{
				NotObject:    "NOT-OBJECT",
				InvalidValue: func(id, reason string) string { return "INVALID<" + id + "|" + reason + ">" },
				UnknownIDs:   func(ids []string) string { return "UNKNOWN<" + strings.Join(ids, "|") + ">" },
			})
		}),
		"parseOptionOverridesWire": overrides(shared.ParseOptionOverridesWire),
		"normalizeOptionOverrides": overrides(shared.NormalizeOptionOverrides),
		"resolveEffectiveOptions": func(c *testvec.Case) {
			var layers []shared.Options
			layerArg, _ := c.JSArg(1).(*jsonx.Array)
			for _, layer := range layerArg.All() {
				layers = append(layers, object(layer))
			}
			c.Check(shared.ResolveEffectiveOptions(object(c.JSArg(0)), layers...), nil)
		},
		"resolveUpstreamOptionsWithSource": func(c *testvec.Case) {
			var layers []shared.OptionLayer
			layerArg, _ := c.JSArg(1).(*jsonx.Array)
			for _, layer := range layerArg.All() {
				scope, _ := object(layer).String("scope")
				layers = append(layers, shared.OptionLayer{Scope: scope, Overrides: object(object(layer).Field("overrides"))})
			}
			got := jsonx.NewObject()
			for _, option := range shared.ResolveUpstreamOptionsWithSource(object(c.JSArg(0)), layers...) {
				got.Set(option.ID, jsonx.NewObject(jsonx.M("value", option.Value), jsonx.M("source", option.Source)))
			}
			c.Check(got, nil)
		},

		"isDirectFallbackId": predicate(shared.IsDirectFallbackID),
		"normalizeProxyFallbackList": func(c *testvec.Case) {
			entries, err := shared.ParseProxyFallbackList(c.Arg(0))
			c.Check(fromProxyEntries(entries), err)
		},
		"isValidUpstreamKind": predicate(shared.IsValidUpstreamKind),
		"assertUpstreamKind": func(c *testvec.Case) {
			c.Check(label(c, 0), shared.AssertUpstreamKind(label(c, 0)))
		},
		"toUpstreamSnapshot": func(c *testvec.Case) {
			record := object(c.Arg(0))
			id, _ := record.String("id")
			kind, _ := record.String("kind")
			version, _ := jsonx.ReadSafeInteger(record.Field("version"))
			got := shared.ToUpstreamSnapshot(&shared.UpstreamRecord{
				ID: id, Kind: kind, Config: record.Field("config"), ProxyFallbackList: proxyEntries(record.Field("proxyFallbackList")),
			}, version)
			c.Check(jsonx.NewObject(jsonx.M("id", got.ID), jsonx.M("kind", got.Kind), jsonx.M("version", jsonx.Int(got.Version)),
				jsonx.M("config", got.Config), jsonx.M("proxyFallbackList", fromProxyEntries(got.ProxyFallbackList))), nil)
		},
		"createSnapshotConfigReader":    checkSnapshotReader,
		"createLayeredUpstreamRegistry": checkRegistry,
		"UpstreamGoneError": func(c *testvec.Case) {
			err := &shared.UpstreamGoneError{UpstreamID: label(c, 0)}
			c.Check(jsonx.NewObject(jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error()),
				jsonx.M("upstreamId", err.UpstreamID)), nil)
		},
		"validateUpstreamPath": func(c *testvec.Case) {
			path, err := shared.ValidateUpstreamPath(c.Arg(0), label(c, 1))
			if err != nil {
				c.Check(jsonx.NewObject(jsonx.M("ok", false), jsonx.M("error", err.Error())), nil)
				return
			}
			c.Check(jsonx.NewObject(jsonx.M("ok", true), jsonx.M("value", path)), nil)
		},
		"joinBaseAndPath": func(c *testvec.Case) { c.Check(shared.JoinBaseAndPath(label(c, 0), label(c, 1)), nil) },
	})
}

func checkDisplaySeries(c *testvec.Case) {
	resolve := func(shared.MetricIdentity, shared.MetricDisplayOptions) *shared.MetricDisplay { return nil }
	if label(c, 2) == "name-a-only" {
		resolve = func(identity shared.MetricIdentity, options shared.MetricDisplayOptions) *shared.MetricDisplay {
			if identity.Name != "a" {
				return nil
			}
			base := shared.MetricDisplay{
				Name: "n", LabelKey: new("k"), LabelValues: jsonx.NewObject(jsonx.M("a", jsonx.Int(1))),
				AxisPriority: 90, WindowSeconds: new(60.0), Form: "line",
			}
			return new(shared.QuotaPercentDisplay(options, shared.UsedQuota, base))
		}
	}
	series, err := shared.ResolveMetricDisplaySeries(samples(c.Arg(0)), metricOptions(c.Arg(1)), resolve)
	got := jsonx.NewArray()
	for _, one := range series {
		o := fromSeries(one.MetricSeries)
		o.Set("display", fromDisplay(one.Display))
		got.Append(o)
	}
	c.Check(testvec.AnyOrder(got), err)
}

func checkSnapshotReader(c *testvec.Case) {
	raw := testvec.Field[*jsonx.Object](c, "upstreams")
	snapshots := map[string]*shared.UpstreamSnapshot{}
	for name, value := range raw.All() {
		id, _ := object(value).String("id")
		kind, _ := object(value).String("kind")
		snapshots[name] = &shared.UpstreamSnapshot{ID: id, Kind: kind, Version: 1, Config: object(value).Field("config")}
	}
	results, _ := c.Raw.Array("parseResults")
	calls := 0
	read := shared.NewSnapshotConfigReader(label(c, 0), func(config jsonx.Value) (any, error) {
		result := results.At(calls)
		calls++
		if thrown, ok := object(result).Object("$throw"); ok {
			message, _ := thrown.String("message")
			return nil, errors.New(message)
		}
		return c.Decode(result), nil
	})
	steps, _ := c.Raw.Array("steps")
	for i, raw := range steps.All() {
		step := object(raw)
		name, _ := step.String("upstream")
		got, err := read(snapshots[name])
		(&testvec.Case{TB: c.TB, Raw: step}).Check(got, err)
		if want, _ := jsonx.ReadSafeInteger(step.Field("parseCalls")); int64(calls) != want {
			c.Errorf("step %d: %d calls, want %d", i, calls, want)
		}
	}
}

type entry struct{ name string }

func (e *entry) UpstreamKind() string {
	kind, _, _ := strings.Cut(e.name, "#")
	return kind
}

func checkRegistry(c *testvec.Case) {
	labels := object(c.Arg(0))
	entryLabel, _ := labels.String("entryLabel")
	registryLabel, _ := labels.String("registryLabel")
	registry := shared.NewLayeredRegistry[*entry](entryLabel, registryLabel)

	entries := map[string]*entry{}
	entryOf := func(v any) *entry {
		name := v.(string)
		if entries[name] == nil {
			entries[name] = &entry{name}
		}
		return entries[name]
	}
	entriesOf := func(v any) []*entry {
		var list []*entry
		for _, name := range strs(v) {
			list = append(list, entryOf(name))
		}
		return list
	}
	names := func(list []*entry) []string {
		names := make([]string, len(list))
		for i, entry := range list {
			names[i] = entry.name
		}
		return names
	}
	found := func(e *entry, ok bool) any {
		if !ok {
			return jsonx.Undefined
		}
		return e.name
	}

	notified := []string{}
	unsubscribe := map[string]func(){}
	steps, _ := c.Raw.Array("steps")
	for i, raw := range steps.All() {
		step := &testvec.Case{TB: c.TB, Raw: object(raw)}
		args := step.Args()
		notified = notified[:0]
		var got any = jsonx.Undefined
		var err error
		switch op := step.Raw.Field("op"); op {
		case "subscribe":
			name := args[0].(string)
			action := ""
			if len(args) > 1 {
				action = args[1].(string)
			}
			unsubscribe[name] = registry.Subscribe(&shared.Listener{Notify: func() error {
				notified = append(notified, name)
				if other, ok := strings.CutPrefix(action, "unsubscribe:"); ok {
					unsubscribe[other]()
				} else if action == "unsubscribe-self" {
					unsubscribe[name]()
				}
				return nil
			}})
		case "unsubscribe":
			unsubscribe[args[0].(string)]()
		case "registerBuiltin":
			err = registry.RegisterBuiltin(entryOf(args[0]))
		case "find":
			got = found(registry.Find(args[0].(string)))
		case "get":
			var e *entry
			if e, err = registry.Get(args[0].(string)); err == nil {
				got = e.name
			}
		case "has":
			got = registry.Has(args[0].(string))
		case "isBuiltin":
			got = registry.IsBuiltin(args[0].(string))
		case "kinds":
			got = registry.Kinds()
		case "getPluginOwner":
			got = nil
			if owner, ok := registry.PluginOwner(args[0].(string)); ok {
				got = owner
			}
		case "setPluginOverlay":
			got, err = registry.SetPluginOverlay(args[0].(string), entriesOf(args[1]))
		case "clearPluginOverlay":
			got, err = registry.ClearPluginOverlay(args[0].(string))
		case "clearPluginOverlaysForTesting":
			got, err = registry.ClearPluginOverlaysForTesting()
		case "replaceAllBuiltinsForTesting":
			var former []*entry
			former, err = registry.ReplaceAllBuiltinsForTesting(entriesOf(args[0]))
			got = names(former)
		default:
			c.Fatalf("step %d: unknown operation %v", i, op)
		}
		step.Check(got, err)
		step.Diff("notified", step.Raw.Field("notified"), notified)
		step.Diff("version", step.Raw.Field("version"), registry.Version())
		step.Diff("list", step.Raw.Field("list"), names(registry.List()))
		if c.Failed() {
			c.Fatalf("at step %d", i)
		}
	}
}
