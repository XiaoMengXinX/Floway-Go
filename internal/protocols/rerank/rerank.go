// Package rerank names the rerank protocols.
package rerank

// Protocol is the format of rerank requests and responses.
type Protocol string

const (
	CohereV1            Protocol = "cohere-v1"
	CohereV2            Protocol = "cohere-v2"
	JinaV1              Protocol = "jina-v1"
	VoyageV1            Protocol = "voyage-v1"
	DashscopeCompatible Protocol = "dashscope-compatible" // upstreams only
	DashscopeNative     Protocol = "dashscope-native"     // upstreams only
)

// Protocols lists all protocols.
var Protocols = []Protocol{CohereV1, CohereV2, JinaV1, VoyageV1, DashscopeCompatible, DashscopeNative}

// DefaultPaths has the path of the endpoint for every protocol.
var DefaultPaths = map[Protocol]string{
	CohereV1:            "/v1/rerank",
	CohereV2:            "/v2/rerank",
	JinaV1:              "/v1/rerank",
	VoyageV1:            "/v1/rerank",
	DashscopeCompatible: "/compatible-api/v1/reranks",
	DashscopeNative:     "/api/v1/services/rerank/text-rerank/text-rerank",
}
