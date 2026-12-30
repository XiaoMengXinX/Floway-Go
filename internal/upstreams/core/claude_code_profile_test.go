package core_test

import (
	"context"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func profilePayload(t *testing.T, raw string) *jsonx.Object {
	t.Helper()
	value, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatalf("parse payload: %v", err)
	}
	object, ok := value.(*jsonx.Object)
	if !ok {
		t.Fatalf("payload is not an object: %T", value)
	}
	return object
}

func profileModel(upstreamModelID string, limits, options *jsonx.Object) *jsonx.Object {
	model := jsonx.NewObject(jsonx.M("upstreamModelId", upstreamModelID))
	if limits != nil {
		model.Set("limits", limits)
	}
	if options != nil {
		model.Set("options", options)
	}
	return model
}

func encoded(t *testing.T, value any) string {
	t.Helper()
	text, err := jsonx.Encode(value)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return string(text)
}

func plainHeaderMap(t *testing.T, headers pipeline.Headers) map[string]string {
	t.Helper()
	entries, err := headers.PlainEntries()
	if err != nil {
		t.Fatalf("headers: %v", err)
	}
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		out[strings.ToLower(entry[0])] = entry[1]
	}
	return out
}

func TestInjectDefaultTemplateKeepsProtectedAndLastCallerBreakpoints(t *testing.T) {
	cached := func(text string) *jsonx.Object {
		return obj("type", "text", "text", text, "cache_control", obj("type", "ephemeral"))
	}
	payload := obj(
		"max_tokens", 16,
		"system", jsonx.NewArray(core.TestClaudeCodeIdentityBlock),
		"messages", jsonx.NewArray(obj("role", "user", "content", jsonx.NewArray(
			cached("a"), cached("b"), cached("c"), cached("d"),
		))),
	)
	out, err := core.InjectDefaultTemplate(payload, "claude-fable-5-1")
	if err != nil {
		t.Fatalf("InjectDefaultTemplate: %v", err)
	}
	system, _ := out.Array("system")
	if got, want := encoded(t, jsonx.NewArray(system.Items()...)), encoded(t, jsonx.NewArray(core.TestClaudeCodeIdentityBlock, core.TestClaudeCodeLeanTemplateBlock)); got != want {
		t.Fatalf("system = %s, want %s", got, want)
	}
	messages, _ := out.Array("messages")
	content, _ := raw(messages.Items()[0]).Array("content")
	items := make([]jsonx.Value, 0, content.Len())
	for _, item := range content.Items() {
		block := raw(item)
		if !block.Has("cache_control") {
			items = append(items, nil)
			continue
		}
		items = append(items, block.Field("cache_control"))
	}
	got := jsonx.NewArray(items...)
	want := jsonx.NewArray(nil, nil, obj("type", "ephemeral"), obj("type", "ephemeral"))
	if encoded(t, got) != encoded(t, want) {
		t.Fatalf("cache_control = %s, want %s", encoded(t, got), encoded(t, want))
	}
}

func TestApplyClaudeCodeMimicryBackfillsRequiredFields(t *testing.T) {
	model := profileModel("claude-sonnet-4-5", obj("max_output_tokens", jsonx.Int(64000)), nil)
	payload := profilePayload(t, `{"messages":[{"role":"user","content":"hi"}]}`)
	out, err := core.ApplyClaudeCodeMimicry(context.Background(), payload, model, "up_test", nil)
	if err != nil {
		t.Fatalf("ApplyClaudeCodeMimicry: %v", err)
	}
	if got := num(out.Field("max_tokens")); got != 64000 {
		t.Fatalf("max_tokens = %v, want 64000", got)
	}
	if got := num(out.Field("temperature")); got != 1 {
		t.Fatalf("temperature = %v, want 1", got)
	}
}

func TestSynthesizeMetadataUserIDMatchesReferenceVector(t *testing.T) {
	payload := profilePayload(t, `{"max_tokens":16,"messages":[{"role":"user","content":"hello"}]}`)
	out, err := core.SynthesizeMetadataUserID(payload, "up_test", nil)
	if err != nil {
		t.Fatalf("SynthesizeMetadataUserID: %v", err)
	}
	metadata, _ := out.Object("metadata")
	userID, _ := metadata.String("user_id")
	parsed, ok := core.ParseClaudeCodeUserID(userID)
	if !ok || !parsed.IsNewFormat {
		t.Fatalf("user_id is not new-format: %q", userID)
	}
	if parsed.AccountUUID != "" || len(parsed.DeviceID) != 64 || parsed.SessionID != "80fb0a05-3393-495f-99f1-686f0c95e983" {
		t.Fatalf("parsed user_id = %+v", parsed)
	}
}

func TestApplyClaudeCodeMimicrySynthesizesSessionBeforeHoisting(t *testing.T) {
	model := profileModel("claude-sonnet-5-1", nil, nil)
	sharedSystem := "You are a careful research assistant. Always cite sources."
	session := func(question string) string {
		payload := profilePayload(t, encoded(t, obj(
			"max_tokens", jsonx.Int(1),
			"system", sharedSystem,
			"messages", jsonx.NewArray(obj("role", "user", "content", question)),
		)))
		out, err := core.ApplyClaudeCodeMimicry(context.Background(), payload, model, "up_test", nil)
		if err != nil {
			t.Fatalf("ApplyClaudeCodeMimicry: %v", err)
		}
		metadata, _ := out.Object("metadata")
		userID, _ := metadata.String("user_id")
		parsed, ok := core.ParseClaudeCodeUserID(userID)
		if !ok {
			t.Fatalf("invalid user_id: %q", userID)
		}
		return parsed.SessionID
	}
	a := session("What is the capital of France?")
	b := session("Who wrote The Great Gatsby?")
	if a == "" || a == b {
		t.Fatalf("session IDs = %q and %q, want distinct", a, b)
	}
}

func TestHoistUserSystemToMessages(t *testing.T) {
	payload := profilePayload(t, `{"max_tokens":16,"messages":[{"role":"user","content":"real question"}],"system":"You are a pirate."}`)
	out := core.HoistUserSystemToMessages(payload)
	if out.Field("system") != jsonx.Undefined {
		t.Fatalf("system = %v, want undefined", out.Field("system"))
	}
	want := `[{"role":"user","content":[{"type":"text","text":"[System Instructions]\nYou are a pirate."}]},{"role":"assistant","content":[{"type":"text","text":"Understood. I will follow these instructions."}]},{"role":"user","content":"real question"}]`
	if got := encoded(t, out.Field("messages")); got != want {
		t.Fatalf("messages = %s, want %s", got, want)
	}
}

func TestInjectBillingBlockFormat(t *testing.T) {
	payload := profilePayload(t, `{"max_tokens":16,"messages":[{"role":"user","content":"hello world"}]}`)
	out, err := core.InjectBillingBlock(payload, nil)
	if err != nil {
		t.Fatalf("InjectBillingBlock: %v", err)
	}
	system, _ := out.Array("system")
	if system.Len() != 1 {
		t.Fatalf("system length = %d, want 1", system.Len())
	}
	block := raw(system.Items()[0])
	if block.Field("type") != "text" {
		t.Fatalf("block type = %v", block.Field("type"))
	}
	text, _ := block.String("text")
	pattern := regexp.MustCompile(`cc_version=([\d.]+)\.([0-9a-f]{3});`)
	match := pattern.FindStringSubmatch(text)
	if match == nil || match[1] != core.ClaudeCliVersion {
		t.Fatalf("billing text = %q", text)
	}
	if !strings.HasPrefix(text, "x-anthropic-billing-header: ") || !strings.HasSuffix(text, "cch=00000;") {
		t.Fatalf("billing text = %q", text)
	}
}

func TestComputeCcVersionFingerprintKnownVector(t *testing.T) {
	body := profilePayload(t, `{"max_tokens":1024,"messages":[{"role":"user","content":"hello world this is a test prompt"}]}`)
	got, err := core.ComputeCcVersionFingerprint("2.1.280", body, nil)
	if err != nil {
		t.Fatalf("ComputeCcVersionFingerprint: %v", err)
	}
	if got != "309" {
		t.Fatalf("fingerprint = %q, want 309", got)
	}
}

func TestPickDefaultTemplateBlockByModel(t *testing.T) {
	classic := []string{"claude-sonnet-4-6", "claude-sonnet-5", "claude-sonnet-5-20260101", "claude-opus-4-7", "custom-model"}
	lean := []string{"claude-opus-5", "claude-opus-5-5[1m]", "us.anthropic.claude-opus-5-5:0", "claude-fable-5-1", "claude-haiku-5-5", "claude-sonnet-5-5", "claude-opus-5-eap"}
	templateFor := func(modelID string) *jsonx.Object {
		payload := profilePayload(t, `{"max_tokens":16,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.333.000; cc_entrypoint=cli; cch=00000;"},{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude.","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"}]}`)
		out, err := core.InjectDefaultTemplate(payload, modelID)
		if err != nil {
			t.Fatalf("InjectDefaultTemplate(%q): %v", modelID, err)
		}
		system, _ := out.Array("system")
		return raw(system.Items()[system.Len()-1])
	}
	for _, id := range classic {
		if got, want := encoded(t, templateFor(id)), encoded(t, core.TestClaudeCodeDefaultTemplateBlock); got != want {
			t.Fatalf("model %q selected %s, want classic template", id, got)
		}
	}
	for _, id := range lean {
		if got, want := encoded(t, templateFor(id)), encoded(t, core.TestClaudeCodeLeanTemplateBlock); got != want {
			t.Fatalf("model %q selected %s, want lean template", id, got)
		}
	}
}

func TestInjectDefaultTemplateRespectsCacheBreakpointCap(t *testing.T) {
	billing := `{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.280.abc;"}`
	identity := `{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude.","cache_control":{"type":"ephemeral"}}`
	cachedSystem := `{"citations":null,"type":"text","text":"caller-supplied cached system fragment","cache_control":{"type":"ephemeral"}}`
	cachedTool := `{"name":"lookup","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral"}}`
	cachedA := `{"citations":null,"type":"text","text":"cached turn A","cache_control":{"type":"ephemeral"}}`
	cachedB := `{"citations":null,"type":"text","text":"cached turn B","cache_control":{"type":"ephemeral"}}`

	build := func(messages string) *jsonx.Object {
		rawPayload := `{"max_tokens":16,"messages":[{"role":"user","content":[` + messages + `]}],"system":[` + billing + `,` + identity + `,` + cachedSystem + `],"tools":[` + cachedTool + `]}`
		out, err := core.InjectDefaultTemplate(profilePayload(t, rawPayload), "claude-sonnet-5")
		if err != nil {
			t.Fatalf("InjectDefaultTemplate: %v", err)
		}
		return out
	}

	atThree := build(cachedA + `,{"type":"text","text":"hi"}`)
	system, _ := atThree.Array("system")
	if system.Len() != 4 || encoded(t, system.Items()[3]) != encoded(t, core.TestClaudeCodeDefaultTemplateBlock) {
		t.Fatalf("atThree system = %s", encoded(t, system.Items()))
	}

	atFour := build(cachedA + `,` + cachedB + `,{"type":"text","text":"hi"}`)
	system, _ = atFour.Array("system")
	last := raw(system.Items()[3])
	if last.Field("text") != core.TestClaudeCodeDefaultTemplateBlock.Field("text") {
		t.Fatalf("atFour template text = %v", last.Field("text"))
	}
	if encoded(t, last.Field("cache_control")) != `{"type":"ephemeral"}` {
		t.Fatalf("atFour template cache_control = %s", encoded(t, last.Field("cache_control")))
	}
	if raw(system.Items()[2]).Has("cache_control") {
		t.Fatalf("atFour cached system kept cache_control: %s", encoded(t, system.Items()[2]))
	}
	tools, _ := atFour.Array("tools")
	if raw(tools.Items()[0]).Has("cache_control") {
		t.Fatalf("atFour cached tool kept cache_control: %s", encoded(t, tools.Items()[0]))
	}
}

func TestInjectDefaultTemplateUpgradesTTLToOneHour(t *testing.T) {
	payload := profilePayload(t, `{"max_tokens":16,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.280.abc;"},{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude.","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"cached 1h","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`)
	out, err := core.InjectDefaultTemplate(payload, "claude-sonnet-5")
	if err != nil {
		t.Fatalf("InjectDefaultTemplate: %v", err)
	}
	system, _ := out.Array("system")
	want := core.TestClaudeCodeDefaultTemplateBlock.ShallowCopy()
	want.Set("cache_control", obj("type", "ephemeral", "ttl", "1h"))
	if got, expected := encoded(t, system.Items()[2]), encoded(t, want); got != expected {
		t.Fatalf("template = %s, want %s", got, expected)
	}
}

func TestShapeClaudeCodeRequestReshapesAndPassesThrough(t *testing.T) {
	ctx := context.Background()
	model := profileModel("claude-sonnet-5-1", nil, nil)

	payload := profilePayload(t, `{"messages":[{"role":"user","content":"hello"}],"system":"concise"}`)
	out, err := core.ShapeClaudeCodeRequest(ctx, core.ClaudeCodeProfileInput{
		UpstreamID:    "relay",
		Model:         model,
		Payload:       payload,
		Headers:       pipeline.Headers{pipeline.Plain("user-agent", "curl/8")},
		AnthropicBeta: []string{"custom-token", core.ClaudeCodeBillingBeta},
	})
	if err != nil {
		t.Fatalf("ShapeClaudeCodeRequest: %v", err)
	}
	if out.Shaped {
		t.Fatal("non-Claude request was reported as shaped")
	}
	headers := plainHeaderMap(t, out.Headers)
	if headers["user-agent"] != "claude-cli/2.1.333 (external, cli)" {
		t.Fatalf("user-agent = %q", headers["user-agent"])
	}
	if headers["x-stainless-runtime-version"] != "v26.12.1" {
		t.Fatalf("x-stainless-runtime-version = %q", headers["x-stainless-runtime-version"])
	}
	if _, ok := headers["x-stainless-helper-method"]; ok {
		t.Fatal("x-stainless-helper-method must not be present")
	}
	beta := strings.Split(headers["anthropic-beta"], ",")
	count := func(token string) int {
		n := 0
		for _, value := range beta {
			if value == token {
				n++
			}
		}
		return n
	}
	if count("custom-token") != 1 || count(core.ClaudeCodeBillingBeta) != 1 || count("oauth-2025-04-20") != 0 {
		t.Fatalf("anthropic-beta = %q", headers["anthropic-beta"])
	}
	if headers["x-claude-code-session-id"] == "" {
		t.Fatal("x-claude-code-session-id is empty")
	}
	if num(out.Payload.Field("max_tokens")) != 32768 {
		t.Fatalf("max_tokens = %v", out.Payload.Field("max_tokens"))
	}
	system, _ := out.Payload.Array("system")
	if system.Len() != 3 {
		t.Fatalf("system length = %d, want 3", system.Len())
	}
	if encoded(t, raw(system.Items()[1]).Field("cache_control")) != `{"type":"ephemeral"}` {
		t.Fatalf("identity cache_control = %s", encoded(t, raw(system.Items()[1]).Field("cache_control")))
	}
	template := raw(system.Items()[2])
	text, _ := template.String("text")
	if !strings.Contains(text, "# Harness") {
		t.Fatalf("template text = %q", text)
	}
	if encoded(t, template.Field("cache_control")) != `{"type":"ephemeral"}` {
		t.Fatalf("template cache_control = %s", encoded(t, template.Field("cache_control")))
	}

	genuineHeaders := pipeline.Headers{
		pipeline.Plain("user-agent", "claude-cli/2.1.280 (external, cli)"),
		pipeline.Plain("x-app", "cli"),
		pipeline.Plain("anthropic-version", "2023-06-01"),
	}
	userID := `{"device_id":"` + strings.Repeat("a", 64) + `","account_uuid":"","session_id":"22222222-2222-4222-8222-222222222222"}`
	genuinePayload := profilePayload(t, `{"max_tokens":4096,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.280; cc_entrypoint=cli;"}],"metadata":{"user_id":`+encoded(t, userID)+`},"messages":[{"role":"user","content":"hello"}]}`)
	genuine, err := core.ShapeClaudeCodeRequest(ctx, core.ClaudeCodeProfileInput{
		UpstreamID:    "relay",
		Model:         model,
		Payload:       genuinePayload,
		Headers:       genuineHeaders,
		AnthropicBeta: []string{core.ClaudeCodeBillingBeta},
	})
	if err != nil {
		t.Fatalf("ShapeClaudeCodeRequest genuine: %v", err)
	}
	if !genuine.Shaped || genuine.Payload != genuinePayload {
		t.Fatalf("genuine request was reshaped: shaped=%v", genuine.Shaped)
	}
	if got, want := encoded(t, genuine.Payload.Field("system")), encoded(t, genuinePayload.Field("system")); got != want {
		t.Fatalf("genuine system = %s, want %s", got, want)
	}
	if got, want := encoded(t, genuine.Payload.Field("metadata")), encoded(t, genuinePayload.Field("metadata")); got != want {
		t.Fatalf("genuine metadata = %s, want %s", got, want)
	}
	if got := plainHeaderMap(t, genuine.Headers)["user-agent"]; got != "claude-cli/2.1.280 (external, cli)" {
		t.Fatalf("genuine user-agent = %q", got)
	}
}

func TestShapeClaudeCodeRequestStripBillingAndCountTokens(t *testing.T) {
	ctx := context.Background()
	model := profileModel("claude-sonnet-5-1", nil, obj("anthropicMessagesStripBillingAttribution", true))

	payload := profilePayload(t, `{"max_tokens":1024,"messages":[{"role":"user","content":"hello"}]}`)
	out, err := core.ShapeClaudeCodeRequest(ctx, core.ClaudeCodeProfileInput{
		UpstreamID:    "relay",
		Model:         model,
		Payload:       payload,
		AnthropicBeta: []string{core.ClaudeCodeBillingBeta},
	})
	if err != nil {
		t.Fatalf("ShapeClaudeCodeRequest strip billing: %v", err)
	}
	system, _ := out.Payload.Array("system")
	for _, item := range system.Items() {
		if text, _ := raw(item).String("text"); strings.Contains(text, "x-anthropic-billing-header") {
			t.Fatalf("billing block survived: %q", text)
		}
	}
	if beta := plainHeaderMap(t, out.Headers)["anthropic-beta"]; strings.Contains(beta, core.ClaudeCodeBillingBeta) {
		t.Fatalf("billing beta survived: %q", beta)
	}

	countPayload := profilePayload(t, `{"messages":[{"role":"user","content":"hello"}]}`)
	count, err := core.ShapeClaudeCodeRequest(ctx, core.ClaudeCodeProfileInput{
		UpstreamID:  "relay",
		Model:       profileModel("claude-sonnet-5-1", nil, nil),
		Payload:     countPayload,
		CountTokens: true,
	})
	if err != nil {
		t.Fatalf("ShapeClaudeCodeRequest count tokens: %v", err)
	}
	if count.Payload != countPayload {
		t.Fatal("count tokens payload was replaced")
	}
	if count.Payload.Field("system") != jsonx.Undefined || count.Payload.Field("max_tokens") != jsonx.Undefined {
		t.Fatalf("count tokens payload was modified: %s", encoded(t, count.Payload))
	}
	if got := plainHeaderMap(t, count.Headers)["user-agent"]; got != "claude-cli/2.1.333 (external, cli)" {
		t.Fatalf("count tokens user-agent = %q", got)
	}
}

type profileBlobStore map[string][]byte

func (s profileBlobStore) Get(_ context.Context, key string) ([]byte, error) {
	return s[key], nil
}

func (s profileBlobStore) GetStream(context.Context, string) (io.ReadCloser, error) {
	return nil, io.EOF
}

type profileRangeStore struct {
	profileBlobStore
	reads []int64
}

func (s *profileRangeStore) GetRange(_ context.Context, key string, offset, length int64) ([]byte, error) {
	s.reads = append(s.reads, length)
	return s.profileBlobStore[key][offset : offset+length], nil
}

func TestProfileReadsOnlyRequiredText(t *testing.T) {
	data := []byte(strings.Repeat("a", 4096))
	n := int64(len(data))
	lazy := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "body", Encoding: jsonx.BlobUTF8, RawByteLength: n, TextByteLength: n}))
	payload := obj("metadata", obj("user_id", "present"), "messages", jsonx.NewArray(obj("role", "user", "content", lazy)))
	store := &profileRangeStore{profileBlobStore: profileBlobStore{"body": data}}
	if _, err := core.ApplyClaudeCodeMimicry(t.Context(), payload, profileModel("m", nil, nil), "up", store); err != nil {
		t.Fatal(err)
	}
	if len(store.reads) != 1 || store.reads[0] != 64 {
		t.Fatalf("range reads = %v, want [64]", store.reads)
	}
	model := profileModel("m", nil, obj("anthropicMessagesStripBillingAttribution", true))
	if _, err := core.ApplyClaudeCodeMimicry(t.Context(), payload, model, "up", nil); err != nil {
		t.Fatalf("unexpected blob read: %v", err)
	}
}

func TestApplyClaudeCodeMimicryUnspillsLazyText(t *testing.T) {
	text := "hello world this is a test prompt"
	data := []byte(text)
	ref := jsonx.BlobRef{
		FileKey:        "blob-key",
		Encoding:       jsonx.BlobUTF8,
		RawByteLength:  int64(len(data)),
		TextByteLength: int64(len(text)),
	}
	lazy := jsonx.NewText(jsonx.BlobChunk(ref))
	payload := obj(
		"max_tokens", jsonx.Int(1024),
		"messages", jsonx.NewArray(obj("role", "user", "content", lazy)),
	)
	model := profileModel("claude-sonnet-5-1", nil, nil)
	store := profileBlobStore{"blob-key": data}

	out, err := core.ApplyClaudeCodeMimicry(context.Background(), payload, model, "up_test", store)
	if err != nil {
		t.Fatalf("ApplyClaudeCodeMimicry: %v", err)
	}
	system, _ := out.Array("system")
	billing := raw(system.Items()[0])
	billingText, _ := billing.String("text")
	inline := profilePayload(t, `{"max_tokens":1024,"messages":[{"role":"user","content":"hello world this is a test prompt"}]}`)
	fingerprint, err := core.ComputeCcVersionFingerprint(core.ClaudeCliVersion, inline, nil)
	if err != nil {
		t.Fatalf("ComputeCcVersionFingerprint: %v", err)
	}
	if !strings.Contains(billingText, "cc_version="+core.ClaudeCliVersion+"."+fingerprint+";") {
		t.Fatalf("billing text = %q, want fingerprint %s", billingText, fingerprint)
	}
	metadata, _ := out.Object("metadata")
	userID, _ := metadata.String("user_id")
	parsed, ok := core.ParseClaudeCodeUserID(userID)
	if !ok {
		t.Fatalf("invalid user_id = %q", userID)
	}
	expected, err := core.SynthesizeMetadataUserID(inline, "up_test", nil)
	if err != nil {
		t.Fatalf("SynthesizeMetadataUserID: %v", err)
	}
	expectedMetadata, _ := expected.Object("metadata")
	expectedUserID, _ := expectedMetadata.String("user_id")
	expectedParsed, _ := core.ParseClaudeCodeUserID(expectedUserID)
	if parsed.SessionID != expectedParsed.SessionID || parsed.DeviceID != expectedParsed.DeviceID {
		t.Fatalf("parsed user_id = %+v, want %+v", parsed, expectedParsed)
	}
}

func TestClaudeCodeProfileRejectsSpilledLazyTextWithoutStore(t *testing.T) {
	data := []byte("hello world this is a test prompt")
	ref := jsonx.BlobRef{
		FileKey:        "blob-key",
		Encoding:       jsonx.BlobUTF8,
		RawByteLength:  int64(len(data)),
		TextByteLength: int64(len(data)),
	}
	lazy := jsonx.NewText(jsonx.BlobChunk(ref))
	body := obj("messages", jsonx.NewArray(obj("role", "user", "content", lazy)))
	if _, err := core.ComputeCcVersionFingerprint("2.1.280", body, nil); err == nil || !strings.Contains(err.Error(), "spilled LazyText") {
		t.Fatalf("ComputeCcVersionFingerprint error = %v", err)
	}
	if _, err := core.SynthesizeMetadataUserID(body, "up_test", nil); err == nil || !strings.Contains(err.Error(), "spilled LazyText") {
		t.Fatalf("SynthesizeMetadataUserID error = %v", err)
	}
	model := profileModel("claude-sonnet-5-1", nil, nil)
	if _, err := core.ApplyClaudeCodeMimicry(context.Background(), body, model, "up_test", nil); err == nil || !strings.Contains(err.Error(), "fileStore") {
		t.Fatalf("ApplyClaudeCodeMimicry error = %v", err)
	}
}

func TestClaudeCodeInputSemantics(t *testing.T) {
	payload := obj("messages", jsonx.NewArray())
	_, err := core.ShapeClaudeCodeRequest(t.Context(), core.ClaudeCodeProfileInput{Payload: payload, CountTokens: true, Headers: pipeline.Headers{pipeline.Plain("bad name", "x")}})
	if err == nil || err.Error() != `Headers.append: "bad name" is an invalid header name.` {
		t.Errorf("headers: %v", err)
	}
	fp, err := core.ComputeCcVersionFingerprint(jsonx.FromUTF16([]uint16{0xd800}), payload, nil)
	if err != nil || fp != "de2" {
		t.Errorf("fingerprint: %s %v", fp, err)
	}
	payload.Set("system", nil)
	_, err = core.ApplyClaudeCodeMimicry(t.Context(), payload, obj("upstreamModelId", "m"), "up", nil)
	if err == nil || err.Error() != "Cannot read properties of null (reading 'some')" {
		t.Errorf("system: %v", err)
	}
}

func TestClaudeCodeRepeatedEmptyHeaders(t *testing.T) {
	payload := profilePayload(t, "{\"max_tokens\":1}")
	for _, tc := range []struct {
		header string
		last   string
		want   bool
	}{
		{"user-agent", "claude-cli/2.1.0", false},
		{"x-app", "", true},
	} {
		headers := pipeline.Headers{pipeline.Plain("anthropic-beta", "test"), pipeline.Plain("anthropic-version", "test")}
		if tc.header == "user-agent" {
			headers = append(headers, pipeline.Plain("x-app", "cli"))
		} else {
			headers = append(headers, pipeline.Plain("user-agent", "claude-cli/2.1.0"))
		}
		headers = append(headers, pipeline.Plain(tc.header, ""), pipeline.Plain(tc.header, tc.last))
		if got, err := core.IsClaudeCodeRequest(headers, payload, "haiku"); err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v, want %v", tc.header, got, err, tc.want)
		}
	}
}
