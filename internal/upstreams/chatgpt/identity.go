package chatgpt

import (
	"errors"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	oa "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

type RequestIdentity struct {
	InstallationID  string
	SessionID       string
	ThreadID        string
	ClientRequestID string
	TurnID          string
	WindowID        string
}

type TurnMetadataOptions struct {
	RequestKind string
	Compaction  *j.Object
}

var CompactionV2TurnMetadata = TurnMetadataOptions{
	RequestKind: "compaction",
	Compaction: j.NewObject(
		j.M("trigger", "manual"),
		j.M("reason", "user_requested"),
		j.M("implementation", "responses_compaction_v2"),
		j.M("phase", "standalone_turn"),
		j.M("strategy", "memento"),
	),
}

type TurnMetadataJSON struct {
	Body   string
	Header string
}

var identityMirroredTurnMetadataKeys = map[string]bool{
	"installation_id": true,
	"session_id":      true,
	"thread_id":       true,
	"turn_id":         true,
	"window_id":       true,
}

var identityMirroredClientMetadataKeys = map[string]bool{
	"x-codex-installation-id": true,
	"session_id":              true,
	"thread_id":               true,
	"x-codex-window-id":       true,
	"turn_id":                 true,
	"x-codex-turn-metadata":   true,
}

func parseTurnMetadata(raw string) *j.Object {
	value, err := j.Parse(raw)
	if err != nil {
		return nil
	}
	object, _ := value.(*j.Object)
	return object
}

func CallerTurnMetadata(headers p.Headers, clientMetadata *j.Object) (*j.Object, error) {
	if raw := StringField(clientMetadata, turnHeader); raw != nil {
		if parsed := parseTurnMetadata(raw.(string)); parsed != nil {
			return parsed, nil
		}
	}
	value, err := TrimHeader(headers, turnHeader)
	if err != nil || value == nil {
		return nil, err
	}
	return parseTurnMetadata(value.(string)), nil
}

func nonEmptyField(record *j.Object, key string) (string, bool) {
	value := StringField(record, key)
	if value == nil {
		return "", false
	}
	return value.(string), true
}

func trimHeaderString(headers p.Headers, name string) (string, bool, error) {
	value, err := TrimHeader(headers, name)
	if err != nil || value == nil {
		return "", false, err
	}
	return value.(string), true, nil
}

func isUserMessageItem(item any) bool {
	object, _ := item.(*j.Object)
	return object.Field("type") == "message" && object.Field("role") == "user"
}

func seedUpToFirstUserMessage(input *j.Array) []any {
	if input == nil {
		return nil
	}
	collected := make([]any, 0, input.Len())
	for _, item := range input.Items() {
		collected = append(collected, item)
		if isUserMessageItem(item) {
			return collected
		}
	}
	return nil
}

func deriveSessionIDFromInput(prefixHasher oa.Hasher, input *j.Array, instructions any) (string, bool, error) {
	seed := seedUpToFirstUserMessage(input)
	if seed == nil {
		return "", false, nil
	}
	if prefixHasher == nil {
		return "", false, errors.New("Deriving a ChatGPT session id requires the caller-scoped responses session hasher")
	}
	var caller any
	if j.IsText(instructions) && j.IsTextNonEmpty(instructions) {
		caller = instructions
	}
	id, err := ContentSessionID(prefixHasher, j.NewArray(caller, j.NewArray(seed...)))
	if err != nil {
		return "", false, err
	}
	return id, true, nil
}

type RequestIdentityArgs struct {
	Headers            p.Headers
	OpenAIDeviceID     string
	Input              *j.Array
	Instructions       any
	ClientMetadata     *j.Object
	ClientTurnMetadata *j.Object
	PrefixHasher       oa.Hasher
}

func BuildRequestIdentity(args RequestIdentityArgs) (RequestIdentity, error) {
	var sessionID string
	var found bool
	var err error
	fields := []*j.Object{args.ClientMetadata, args.ClientTurnMetadata}
	for _, object := range fields {
		if sessionID, found = nonEmptyField(object, "session_id"); found {
			break
		}
	}
	if !found {
		for _, name := range []string{"session-id", "session_id"} {
			if sessionID, found, err = trimHeaderString(args.Headers, name); err != nil {
				return RequestIdentity{}, err
			}
			if found {
				break
			}
		}
	}
	if !found {
		if sessionID, found, err = deriveSessionIDFromInput(args.PrefixHasher, args.Input, args.Instructions); err != nil {
			return RequestIdentity{}, err
		}
	}
	if !found {
		sessionID = UUIDV7()
	}

	var threadID string
	for _, object := range fields {
		if threadID, found = nonEmptyField(object, "thread_id"); found {
			break
		}
	}
	if !found {
		if threadID, found, err = trimHeaderString(args.Headers, "thread-id"); err != nil {
			return RequestIdentity{}, err
		}
	}
	if !found {
		threadID = sessionID
	}

	clientRequestID, found, err := trimHeaderString(args.Headers, "x-client-request-id")
	if err != nil {
		return RequestIdentity{}, err
	}
	if !found {
		clientRequestID = threadID
	}

	installationID, found := nonEmptyField(args.ClientMetadata, "x-codex-installation-id")
	if !found {
		installationID, found = nonEmptyField(args.ClientTurnMetadata, "installation_id")
	}
	if !found {
		installationID = args.OpenAIDeviceID
	}

	windowID, found := nonEmptyField(args.ClientMetadata, "x-codex-window-id")
	if !found {
		windowID, found = nonEmptyField(args.ClientTurnMetadata, "window_id")
	}
	if !found {
		if windowID, found, err = trimHeaderString(args.Headers, "x-codex-window-id"); err != nil {
			return RequestIdentity{}, err
		}
	}
	if !found {
		windowID = threadID + ":0"
	}

	var turnID string
	for _, object := range fields {
		if turnID, found = nonEmptyField(object, "turn_id"); found {
			break
		}
	}
	if !found {
		turnID = UUIDV7()
	}

	return RequestIdentity{
		InstallationID:  installationID,
		SessionID:       sessionID,
		ThreadID:        threadID,
		ClientRequestID: clientRequestID,
		TurnID:          turnID,
		WindowID:        windowID,
	}, nil
}

func buildTurnMetadata(identity RequestIdentity, options TurnMetadataOptions, clientOverrides *j.Object) *j.Object {
	base := j.NewObject(
		j.M("installation_id", identity.InstallationID),
		j.M("session_id", identity.SessionID),
		j.M("thread_id", identity.ThreadID),
		j.M("turn_id", identity.TurnID),
		j.M("window_id", identity.WindowID),
		j.M("request_kind", options.RequestKind),
	)
	if options.Compaction != nil {
		base.Set("compaction", options.Compaction)
	}
	for key, value := range clientOverrides.All() {
		if key != "__proto__" && !identityMirroredTurnMetadataKeys[key] {
			base.Set(key, value)
		}
	}
	return base
}

func BuildTurnMetadataJSON(identity RequestIdentity, options TurnMetadataOptions, clientOverrides *j.Object) TurnMetadataJSON {
	turnMetadata := buildTurnMetadata(identity, options, clientOverrides)
	header := j.NewObject()
	for key, value := range turnMetadata.All() {
		if key != omittedTurnField {
			header.Set(key, value)
		}
	}
	return TurnMetadataJSON{Body: common.JSONText(turnMetadata), Header: common.JSONText(header)}
}

func BuildClientMetadata(identity RequestIdentity, turnMetadataJSON string) *j.Object {
	return j.NewObject(
		j.M("x-codex-installation-id", identity.InstallationID),
		j.M("session_id", identity.SessionID),
		j.M("thread_id", identity.ThreadID),
		j.M("x-codex-window-id", identity.WindowID),
		j.M("turn_id", identity.TurnID),
		j.M("x-codex-turn-metadata", turnMetadataJSON),
	)
}

func mergeClientMetadata(identity RequestIdentity, turnMetadataJSON string, callerClientMetadata *j.Object) *j.Object {
	out := BuildClientMetadata(identity, turnMetadataJSON)
	for key, value := range callerClientMetadata.All() {
		if key != "__proto__" && !identityMirroredClientMetadataKeys[key] {
			out.Set(key, value)
		}
	}
	return out
}

func buildCodexTransportWireHeaders(transportHeaders p.Headers, identity RequestIdentity, turnMetadataJSON *string, responsesLite bool) p.Headers {
	headers := p.Headers{
		p.Plain("originator", Originator),
		p.Plain("user-agent", UserAgent),
		p.Plain("version", CLIVersion),
	}
	headers = append(headers, transportHeaders...)
	headers = append(headers,
		p.Plain("session-id", identity.SessionID),
		p.Plain("thread-id", identity.ThreadID),
		p.Plain("x-client-request-id", identity.ClientRequestID),
		p.Plain("x-codex-window-id", identity.WindowID),
	)
	if turnMetadataJSON != nil {
		headers = append(headers, p.Plain(turnHeader, *turnMetadataJSON))
	}
	if responsesLite {
		headers = append(headers, p.Plain(LiteHeader, "true"))
	}
	return headers
}

func BuildCodexWireHeaders(accept string, identity RequestIdentity, turnMetadataJSON *string, responsesLite bool) p.Headers {
	return buildCodexTransportWireHeaders(p.Headers{
		p.Plain("accept", accept),
		p.Plain("content-type", "application/json"),
	}, identity, turnMetadataJSON, responsesLite)
}

func BuildCodexWebSocketWireHeaders(identity RequestIdentity, turnMetadataJSON string, responsesLite bool) p.Headers {
	return buildCodexTransportWireHeaders(p.Headers{
		p.Plain("openai-beta", WebSocketBeta),
	}, identity, &turnMetadataJSON, responsesLite)
}
