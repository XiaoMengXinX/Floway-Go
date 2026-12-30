package contracts

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// DumpErrorSchema describes why a request failed:
//
//	{kind: "upstream" | "gateway"} or {kind: "failed", reason}
var DumpErrorSchema = zodx.DiscriminatedUnion("kind",
	zodx.StrictObject(zodx.F("kind", zodx.Literal("upstream"))),
	zodx.StrictObject(zodx.F("kind", zodx.Literal("gateway"))),
	zodx.StrictObject(zodx.F("kind", zodx.Literal("failed")), zodx.F("reason", zodx.String())),
)

// DumpUpstreamRefSchema describes the upstream of a request.
var DumpUpstreamRefSchema = zodx.StrictObject(
	zodx.F("id", zodx.String()),
	zodx.F("name", zodx.String()),
	zodx.F("kind", zodx.String().Regex(shared.UpstreamKindPattern, "Invalid upstream kind")),
	zodx.F("hue", zodx.Number()),
)

// DumpTargetAPISchema accepts the protocols that requests are translated to.
var DumpTargetAPISchema = zodx.Enum(
	"anthropicMessages", "geminiGenerateContent", "openaiResponses", "openaiChatCompletions",
	"openaiImagesGenerations", "openaiImagesEdits",
)

// DumpMetadataSchema describes a recorded request.
var DumpMetadataSchema = zodx.StrictObject(
	zodx.F("id", zodx.String()),
	zodx.F("startedAt", zodx.Number()),
	zodx.F("completedAt", zodx.Number()),
	zodx.F("method", zodx.String()),
	zodx.F("path", zodx.String()),
	zodx.F("status", zodx.Number().Nullable()),
	zodx.F("upstream", DumpUpstreamRefSchema.Nullable()),
	zodx.F("model", zodx.String().Nullable()),
	zodx.F("inputTokens", zodx.Number().Nullable()),
	zodx.F("outputTokens", zodx.Number().Nullable()),
	zodx.F("requestBytes", zodx.Number()),
	zodx.F("responseBytes", zodx.Number()),
	zodx.F("durationMs", zodx.Number()),
	zodx.F("ttftMs", zodx.Number().Nullable().OrUndefined()),
	zodx.F("error", DumpErrorSchema.Nullable()),
	zodx.F("targetApi", DumpTargetAPISchema.Nullable().OrUndefined()),
	zodx.F("clientDisconnected", zodx.Boolean().ExactOptional()),
)

// PersistedDumpMetadataSchema is [DumpMetadataSchema] as stored, without the
// upstream.
var PersistedDumpMetadataSchema = DumpMetadataSchema.Omit("upstream")

// DumpHeadersSchema accepts lists of names and values.
var DumpHeadersSchema = zodx.Array(zodx.Tuple(zodx.String(), zodx.String()))

// DumpBodyDescriptorSchema describes a stored body.
var DumpBodyDescriptorSchema = zodx.StrictObject(
	zodx.F("key", zodx.String()),
	zodx.F("type", zodx.Enum("bytes", "events", "capture")),
	zodx.F("encoding", bodyEncodingSchema.ExactOptional()),
)

var dumpProtocolFrameSchema = zodx.DiscriminatedUnion("type",
	zodx.StrictObject(zodx.F("type", zodx.Literal("event")), zodx.F("event", zodx.Unknown())),
	zodx.StrictObject(zodx.F("type", zodx.Literal("done"))),
)

// DumpStreamEventSchema describes an event of a streamed response and when it
// arrived.
var DumpStreamEventSchema = zodx.StrictObject(
	zodx.F("frame", dumpProtocolFrameSchema),
	zodx.F("ts", zodx.Number()),
)

// DumpStreamEventsSchema accepts lists of events.
var DumpStreamEventsSchema = zodx.Array(DumpStreamEventSchema)

var bodyEncodingSchema = zodx.Enum("utf8", "base64")

// rawBodySchema describes a body as text.
var rawBodySchema = zodx.StrictObject(
	zodx.F("encoding", bodyEncodingSchema),
	zodx.F("data", zodx.String()),
)

var storedBodySchema = zodx.Union(rawBodySchema, zodx.StrictObject(
	zodx.F("fileKey", zodx.String().Min(1)),
	zodx.F("encoding", bodyEncodingSchema),
))

// captureSchema describes the HTTP traffic of a request with bodies of the given
// form.
func captureSchema(body zodx.Schema) zodx.ObjectType {
	return zodx.StrictObject(
		zodx.F("exchanges", zodx.Array(zodx.StrictObject(
			zodx.F("upstreamId", zodx.String()),
			zodx.F("request", zodx.StrictObject(
				zodx.F("url", zodx.String()),
				zodx.F("method", zodx.String()),
				zodx.F("headers", DumpHeadersSchema),
				zodx.F("body", body),
			)),
			zodx.F("response", zodx.Nullable(zodx.StrictObject(
				zodx.F("body", body),
				zodx.F("complete", zodx.Boolean()),
				zodx.F("error", zodx.String().Nullable()),
				zodx.F("status", zodx.Number()),
				zodx.F("headers", DumpHeadersSchema),
			))),
			zodx.F("error", zodx.String().Nullable()),
		))),
		zodx.F("response", zodx.StrictObject(
			zodx.F("body", body),
			zodx.F("complete", zodx.Boolean()),
			zodx.F("error", zodx.String().Nullable()),
		).ExactOptional()),
	)
}

// DumpCaptureSchema describes HTTP traffic as sent to the dashboard.
var DumpCaptureSchema = captureSchema(rawBodySchema)

// DumpStoredCaptureSchema validates the gzip file's complete JSON document.
var DumpStoredCaptureSchema = zodx.StrictObject(
	zodx.F("capture", captureSchema(storedBodySchema)),
	zodx.F("upstream", zodx.StrictObject(
		zodx.F("status", zodx.Number().Nullable()),
		zodx.F("headers", DumpHeadersSchema),
		zodx.F("body", zodx.DiscriminatedUnion("type",
			zodx.StrictObject(
				zodx.F("type", zodx.Literal("stream")),
				zodx.F("events", DumpStreamEventsSchema),
			),
			zodx.StrictObject(zodx.F("type", zodx.Literal("bytes")), zodx.F("body", storedBodySchema)),
			zodx.StrictObject(zodx.F("type", zodx.Literal("none"))),
		)),
	).ExactOptional()),
)

// DumpBrokerFrameSchema describes the announcement of a new dump.
var DumpBrokerFrameSchema = zodx.StrictObject(
	zodx.F("event", zodx.Literal("appended")),
	zodx.F("data", DumpMetadataSchema),
)
