package geminigeneratecontent

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	cc "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	u "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const (
	webName           = "google_search"
	imageName         = "google_image_search"
	urlName           = "google_browse"
	webType           = "GOOGLE_SEARCH_WEB"
	imageType         = "GOOGLE_SEARCH_IMAGE"
	urlType           = "URL_CONTEXT"
	maxExcludeDomains = 2000
)

type toolSpec struct{ kind, base, prefix, description, arg, help, invalid, notice, limit string }

var registrations = []toolSpec{
	{webType, webName, "gs_", "Search the web for relevant information when up-to-date knowledge or factual verification is needed. The results will include relevant snippets from web pages.", "queries", "The list of queries to issue searches with", "Invalid Google Search replay data", "Prior Google Search results were not preserved in conversation history. Call google_search again if you need them.", "Web search iteration limit (30) reached. Summarize what you have already found and answer the user directly."},
	{imageType, imageName, "gi_", "Searches for images based on a list of text queries.", "queries", "The entities to search for.", "Invalid Google Image Search replay data", "Prior Google Image Search results were not preserved in conversation history. Call google_image_search again if you need them.", "Image search iteration limit (30) reached. Answer using the images already retrieved."},
	{urlType, urlName, "uc_", "Extract all content from the given list of URLs.", "urls", "The list of URLs to extract content from", "Invalid URL Context replay data", "Prior URL context contents were not preserved in conversation history. Call google_browse again if you need them.", "URL context iteration limit (30) reached. Answer using the pages already retrieved."},
}

type helper struct {
	toolSpec
	name      string
	enabled   bool
	grounding object
	metadata  *j.Array
}
type prepared struct {
	payload object
	include bool
	tools   []*helper
	active  map[string]*helper
	options object
	codec   roundtrip.SidecarCodec
}

func (h *helper) declaration() object {
	param := j.NewObject(j.M("type", "ARRAY"), j.M("description", h.help), j.M("items", j.NewObject(j.M("type", "STRING"))))
	schema := j.NewObject(j.M("type", "OBJECT"), j.M("properties", j.NewObject(j.M(h.arg, param))), j.M("required", j.NewArray(h.arg)))
	return j.NewObject(j.M("name", h.name), j.M("description", h.description), j.M("parameters", schema))
}
func normalizeDomains(v any, path string) (*j.Array, string) {
	domains, ok := v.(*j.Array)
	if !ok {
		return nil, path + " must be an array of domain strings."
	}
	if domains.Len() > maxExcludeDomains {
		return nil, path + " accepts at most 2000 entries."
	}
	out := j.NewArray()
	seen := map[string]bool{}
	for i, item := range domains.All() {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Sprintf("%s[%d] must be a string.", path, i)
		}
		s = j.Trim(s)
		lower := strings.ToLower(s)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			s, _ = websearch.ExtractURLHostname(s)
		}
		if domain, ok := websearch.NormalizeDomainEntry(s); ok && !seen[domain] {
			out.Append(domain)
			seen[domain] = true
		}
	}
	return out, ""
}
func timestamp(v any, path string) (time.Time, string) {
	s, _ := v.(string)
	if j.Trim(s) == "" {
		return time.Time{}, path + " must be a non-empty RFC 3339 timestamp string."
	}
	t, ok := u.ParseDate(s)
	if !ok {
		return time.Time{}, path + " is not a valid RFC 3339 timestamp: '" + s + "'."
	}
	return t, ""
}
func searchConfig(tools *j.Array, retrieval object) (enabled map[string]bool, options object, message string) {
	enabled = map[string]bool{}
	var domains *j.Array
	var after, before any
	web, image, declared := true, false, false
	for i, v := range tools.All() {
		tool := as(v)
		path := fmt.Sprintf("tools[%d].googleSearch", i)
		if has(tool, "googleSearch") {
			declared = true
			config := field(tool, "googleSearch")
			if config == nil {
				return nil, nil, path + " must be an object."
			}
			if has(config, "timeRangeFilter") && config.Field("timeRangeFilter") != nil {
				filter := field(config, "timeRangeFilter")
				base := path + ".timeRangeFilter"
				if filter == nil {
					return nil, nil, base + " must be an object."
				}
				var times [2]time.Time
				for i, k := range []string{"startTime", "endTime"} {
					if has(filter, k) {
						date, msg := timestamp(filter.Field(k), base+"."+k)
						if msg != "" {
							return nil, nil, msg
						}
						times[i] = date
					}
				}
				if has(filter, "startTime") && has(filter, "endTime") && times[0].After(times[1]) {
					after, before = nil, nil
				} else {
					if has(filter, "startTime") {
						after = filter.Field("startTime")
					}
					if has(filter, "endTime") {
						before = filter.Field("endTime")
					}
				}
			}
			if has(config, "searchTypes") && config.Field("searchTypes") != nil {
				types := field(config, "searchTypes")
				if types == nil {
					return nil, nil, path + ".searchTypes must be an object."
				}
				for _, key := range []string{"webSearch", "imageSearch"} {
					value := types.Field(key)
					if value != nil && value != j.Undefined && as(value) == nil {
						return nil, nil, path + ".searchTypes." + key + " must be an object."
					}
				}
				hasWeb, hasImage := field(types, "webSearch") != nil, field(types, "imageSearch") != nil
				if hasWeb || hasImage {
					web, image = hasWeb, hasImage
				}
			}
			if has(config, "excludeDomains") && config.Field("excludeDomains") != nil {
				blocked, msg := normalizeDomains(config.Field("excludeDomains"), path+".excludeDomains")
				if msg != "" {
					return nil, nil, msg
				}
				domains = blocked
			}
		}
		if has(tool, "googleSearchRetrieval") {
			if field(tool, "googleSearchRetrieval") == nil {
				return nil, nil, path + "Retrieval must be an object."
			}
			web, declared = true, true
		}
	}
	if declared {
		enabled[webType] = web
		enabled[imageType] = image
	}
	options = j.NewObject()
	if domains.Len() > 0 {
		options.Set("blockedDomains", domains)
	}
	if after != nil {
		options.Set("publishedAfter", after)
	}
	if before != nil {
		options.Set("publishedBefore", before)
	}
	if language := j.Trim(str(retrieval, "languageCode")); language != "" {
		options.Set("language", language)
	}
	loc := field(retrieval, "latLng")
	lat, ok := j.ReadFinite(loc.Field("latitude"))
	lng, valid := j.ReadFinite(loc.Field("longitude"))
	if ok && valid {
		options.Set("userLocation", j.NewObject(j.M("coordinates", j.NewObject(j.M("latitude", j.Float(lat)), j.M("longitude", j.Float(lng))))))
	}
	return enabled, options, ""
}
func hasHistory(payload object, kinds ...string) bool {
	for _, v := range arr(payload, "contents").All() {
		turn := as(v)
		if str(turn, "role") != "model" {
			continue
		}
		for _, part := range arr(turn, "parts").All() {
			for _, key := range []string{"toolCall", "toolResponse"} {
				if slices.Contains(kinds, str(field(as(part), key), "toolType")) {
					return true
				}
			}
		}
	}
	return false
}
func occupiedNames(payload object) map[string]bool {
	names := map[string]bool{}
	for _, tool := range arr(payload, "tools").All() {
		for _, d := range arr(as(tool), "functionDeclarations").All() {
			names[str(as(d), "name")] = true
		}
	}
	for _, turn := range arr(payload, "contents").All() {
		for _, v := range arr(as(turn), "parts").All() {
			for _, key := range []string{"functionCall", "functionResponse"} {
				names[str(field(as(v), key), "name")] = true
			}
		}
	}
	for _, v := range arr(field(field(payload, "toolConfig"), "functionCallingConfig"), "allowedFunctionNames").All() {
		if name, ok := v.(string); ok {
			names[name] = true
		}
	}
	return names
}
func resolveName(base string, names map[string]bool) (string, error) {
	for i := 1; i <= 1000; i++ {
		name := base
		if i > 1 {
			name += "_" + strconv.Itoa(i)
		}
		if !names[name] {
			names[name] = true
			return name, nil
		}
	}
	return "", errors.New("Unable to resolve a free server tool function name for " + base)
}

var searchKeys = []string{"googleSearch", "googleSearchRetrieval"}

const urlKey = "urlContext"

func rewriteTools(payload object, tools []*helper) (object, error) {
	remove := map[string]bool{}
	decls, names := j.NewArray(), j.NewArray()
	for _, h := range tools {
		if !h.enabled {
			continue
		}
		if h.kind == urlType {
			remove[urlKey] = true
		} else {
			for _, k := range searchKeys {
				remove[k] = true
			}
		}
		decls.Append(h.declaration())
		names.Append(h.name)
	}
	out := without(payload, "tools", "toolConfig")
	groups := j.NewArray()
	inserted, clients := false, false
	for _, v := range arr(payload, "tools").All() {
		group := j.NewObject()
		for k, val := range as(v).All() {
			if val == j.Undefined {
				continue
			}
			if remove[k] {
				if !inserted {
					groups.Append(j.NewObject(j.M("functionDeclarations", decls)))
					inserted = true
				}
			} else {
				group.Set(k, val)
			}
		}
		if group.Len() > 0 {
			groups.Append(group)
		}
		if arr(group, "functionDeclarations").Len() > 0 {
			clients = true
		}
	}
	if !inserted && decls.Len() > 0 {
		return nil, errors.New("Hosted server-tool registration did not match any request tool")
	}
	if groups.Len() > 0 {
		out.Set("tools", groups)
	}
	config := field(payload, "toolConfig")
	next := without(config, "includeServerSideToolInvocations", "functionCallingConfig")
	if remove["googleSearch"] {
		next.Delete("retrievalConfig")
	}
	fn := field(config, "functionCallingConfig")
	if fn != nil && decls.Len() > 0 {
		allowed := arr(fn, "allowedFunctionNames")
		switch mode := str(fn, "mode"); {
		case mode == "NONE" && clients:
			fn = with(with(fn, "mode", "VALIDATED"), "allowedFunctionNames", names)
		case mode == "NONE" || mode == "ANY" && !clients:
			fn = nil
		case allowed.Len() > 0:
			merged := j.NewArray()
			for _, v := range slices.Concat(allowed.Items(), names.Items()) {
				if !slices.Contains(merged.Items(), v) {
					merged.Append(v)
				}
			}
			fn = with(fn, "allowedFunctionNames", merged)
		}
	}
	if fn != nil {
		next.Set("functionCallingConfig", fn)
	}
	if next.Len() > 0 {
		out.Set("toolConfig", next)
	}
	return out, nil
}
func prepareTools(payload, model object, target core.ProtocolOp, s *c.GatewayServices) (*prepared, string, error) {
	opts := field(model, "options")
	search := target != op || str(opts, "geminiGenerateContentWebSearch") == "shim"
	browse := target != op || str(opts, "geminiGenerateContentUrlContext") == "shim"
	if !search && !browse {
		return nil, "", nil
	}
	tools, config := arr(payload, "tools"), field(payload, "toolConfig")
	req := &prepared{include: config.Field("includeServerSideToolInvocations") == true, active: map[string]*helper{}}
	enabled := map[string]bool{}
	if search {
		var msg string
		enabled, req.options, msg = searchConfig(tools, field(config, "retrievalConfig"))
		if msg != "" {
			return nil, msg, nil
		}
	}
	if browse {
		for i, v := range tools.All() {
			if has(as(v), urlKey) {
				if field(as(v), urlKey) == nil {
					return nil, fmt.Sprintf("tools[%d].urlContext must be an object.", i), nil
				}
				enabled[urlType] = true
			}
		}
	}
	for _, spec := range registrations {
		if (spec.kind == urlType && !browse) || (spec.kind != urlType && !search) {
			continue
		}
		if enabled[spec.kind] || hasHistory(payload, spec.kind) {
			req.tools = append(req.tools, &helper{toolSpec: spec, enabled: enabled[spec.kind]})
		}
	}
	if len(req.tools) == 0 {
		return nil, "", nil
	}
	names := occupiedNames(payload)
	for _, h := range req.tools {
		name, err := resolveName(h.base, names)
		if err != nil {
			return nil, "", err
		}
		h.name = name
		if h.enabled {
			req.active[name] = h
		}
	}
	out, err := rewriteTools(payload, req.tools)
	if err != nil {
		return nil, "", err
	}
	f, err := cc.SidecarCodecFactoryFor(s.Auth)
	if err != nil {
		return nil, "", err
	}
	req.codec = f.CodecFor(cc.GeminiGenerateContentHostedToolCall)
	expanded, err := req.expandHistory(arr(payload, "contents"))
	if err != nil {
		return nil, "", err
	}
	out.Set("contents", expanded)
	req.payload = out
	return req, "", nil
}
func rewriteHosted(payload, model object, target core.ProtocolOp, s *c.GatewayServices) (object, string, error) {
	req, msg, err := prepareTools(payload, model, target, s)
	if req == nil {
		return payload, msg, err
	}
	return req.payload, "", nil
}
