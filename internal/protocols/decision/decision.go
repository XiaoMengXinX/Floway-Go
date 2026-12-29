// Package decision names the decision protocols.
package decision

// Protocol is the format of decision requests and responses. A model supports
// only one.
type Protocol string

const (
	TypesafeSystemOne Protocol = "typesafe-systemone"
	OpenAIDecisions   Protocol = "openai-decisions"
	GeminiDecisions   Protocol = "gemini-decisions"
)

// Protocols lists all protocols.
var Protocols = []Protocol{TypesafeSystemOne, OpenAIDecisions, GeminiDecisions}

// DefaultPaths has the path of the endpoint for every protocol.
var DefaultPaths = map[Protocol]string{
	TypesafeSystemOne: "/v1/systemone",
	OpenAIDecisions:   "/v1/decisions",
	GeminiDecisions:   "/v1beta/decisions",
}
