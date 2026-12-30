package core

import (
	"context"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

// ResponsesPrefixHashDomain separates the hashes of conversations from others.
const ResponsesPrefixHashDomain = "floway:egress-prefix:v3"

const (
	responsesPropsHashDomain    = "floway:egress-request-props:v1"
	responsesMaxLookupCandidate = 4
)

// ResponsesSessionStore finds the responses that upstreams have stored by the
// conversation that led to them.
type ResponsesSessionStore interface {
	// PrefixHasher computes hashes that only the present user can produce.
	PrefixHasher() openairesponses.Hasher
	// LookupLongestPrefix returns the record of the first hash that has one which
	// expires after nowMs, or nil.
	LookupLongestPrefix(ctx context.Context, upstreamID string, hashes []string, nowMs float64) (*ResponsesSessionRecord, error)
	Upsert(ctx context.Context, record ResponsesSessionRecord) error
	// DeleteAncestors deletes the record of a hash and those it descends from,
	// and returns how many these are.
	DeleteAncestors(ctx context.Context, upstreamID, prefixHash string) (int, error)
}

// ResponsesSessionRecord says that an upstream stores a response after which the
// conversation has a hash.
type ResponsesSessionRecord struct {
	UpstreamID       string
	PrefixHash       string
	ResponseID       string
	ParentPrefixHash *string // of the response that was continued, or nil
	ExpiresAt        float64 // in Unix milliseconds
}

// requestPropsIgnoredKeys are the members of a request that may differ between a
// response and its continuation.
var requestPropsIgnoredKeys = []string{
	"input", "previous_response_id", "stream", "stream_options", "background", "generate", "client_metadata",
	"access_programs", "request_country",
	"__proto__", // Assignment to a fresh JS object creates no own property.
}

// ResponsesRequestPropsHash returns a hash of everything in a request that a
// response must share with one that it continues on the same connection.
func ResponsesRequestPropsHash(hasher openairesponses.Hasher, payload *jsonx.Object) (string, error) {
	props := payload.ShallowCopy()
	for _, key := range requestPropsIgnoredKeys {
		props.Delete(key)
	}
	stream := hasher.NewStream(nil)
	if err := openairesponses.WriteValue(stream, responsesPropsHashDomain); err != nil {
		return "", err
	}
	if err := openairesponses.WriteValue(stream, props); err != nil {
		return "", err
	}
	return stream.Finalize(), nil
}

// ResponsesPrefixSeed returns the state of a conversation without any items.
// Conversations of different scopes or models have different hashes.
func ResponsesPrefixSeed(hasher openairesponses.Hasher, scopeKey, upstreamModelID string) (*openairesponses.HistoryState, error) {
	stream := hasher.NewStream(nil)
	err := openairesponses.WriteValue(stream, jsonx.NewArray(ResponsesPrefixHashDomain, scopeKey, upstreamModelID))
	if err != nil {
		return nil, err
	}
	return openairesponses.NewHistoryState(stream.Checkpoint()), nil
}

// PrefixCandidate is a point at which a request may continue a stored response.
type PrefixCandidate struct {
	SplitIndex int // the number of input items that the response covers
	PrefixHash string
}

// PrefixScan holds the candidates of a request, the longest first, and the state
// after the items that were hashed for them.
type PrefixScan struct {
	Candidates    []PrefixCandidate
	HashedThrough int
	State         *openairesponses.HistoryState
}

// ScanResponsesPrefixes hashes the prefixes of input that end where output of the
// model is followed by input of the client. Only the last few are considered.
func ScanResponsesPrefixes(hasher openairesponses.Hasher, seed *openairesponses.HistoryState, input []*jsonx.Object) (PrefixScan, error) {
	scan := PrefixScan{State: seed}
	boundaries := boundaryIndices(input)
	if len(boundaries) == 0 {
		return scan, nil
	}
	cursor := openairesponses.NewHistoryCursor(hasher, seed)
	for _, boundary := range boundaries {
		for _, item := range input[scan.HashedThrough:boundary] {
			if err := cursor.Feed(item); err != nil {
				return PrefixScan{}, err
			}
		}
		hash, err := cursor.FlushAndFinalize()
		if err != nil {
			return PrefixScan{}, err
		}
		scan.Candidates = append(scan.Candidates, PrefixCandidate{boundary, hash})
		scan.HashedThrough = boundary
	}
	scan.State = cursor.State()
	slices.Reverse(scan.Candidates)
	return scan, nil
}

func boundaryIndices(input []*jsonx.Object) []int {
	var indices []int
	sawOutput := false // other than reasoning
	for i, item := range input {
		if openairesponses.IsOutputBoundaryItem(item) {
			if itemType, _ := item.String("type"); itemType != "reasoning" {
				sawOutput = true
			}
			continue
		}
		if i > 0 && sawOutput {
			indices = append(indices, i)
		}
		sawOutput = false
	}
	return indices[max(0, len(indices)-responsesMaxLookupCandidate):]
}

// ReplayableInputItems converts the output of a response to the items by which a
// client repeats it. ok is false if one of them cannot be repeated.
func ReplayableInputItems(output []jsonx.Value) (items []*jsonx.Object, ok bool, err error) {
	items = make([]*jsonx.Object, 0, len(output))
	for _, value := range output {
		object, _ := value.(*jsonx.Object)
		if object == nil {
			if _, array := value.(*jsonx.Array); array || jsonx.IsRawJSON(value) {
				return nil, false, nil
			}
			return nil, false, jsonx.TypeErrorf("Cannot use 'in' operator to search for 'created_by' in %s", common.StringOf(value))
		}
		item, err := openairesponses.ToInputItem(object)
		if err != nil || item == nil {
			return nil, false, err
		}
		items = append(items, item)
	}
	return items, true, nil
}

// LastCompactionIndex returns the index of the last item that holds a compacted
// conversation, or -1.
func LastCompactionIndex(items []*jsonx.Object) int {
	for i, item := range slices.Backward(items) {
		if openairesponses.IsCompactionItem(item) {
			return i
		}
	}
	return -1
}

// ResponsesExpiresAt returns when a record expires, which is somewhat before the
// upstream deletes the response. Times are in Unix milliseconds.
func ResponsesExpiresAt(nowMs, retentionSeconds float64) float64 {
	ttl := retentionSeconds * 1000
	return nowMs + ttl - min(60000, math.Floor(ttl*0.1))
}

// PreviousResponseMismatch says why an upstream has refused to continue a
// response.
type PreviousResponseMismatch string

const (
	MismatchNone        PreviousResponseMismatch = "none" // it has not
	MismatchNotFound    PreviousResponseMismatch = "not_found"
	MismatchUnsupported PreviousResponseMismatch = "unsupported"
)

var (
	previousResponseMention    = regexp.MustCompile(`\b(previous_response_id|previous response)\b`)
	unsupportedMessage         = regexp.MustCompile(`\b(unsupported|not supported)\b`)
	mismatchKeyword            = regexp.MustCompile(`\b(not found|does not exist|invalid|expired|unknown|cannot be used|cannot be resolved)\b`)
	notFoundWithResponseObject = regexp.MustCompile(`\bresponse\b[^\n\r\x{2028}\x{2029}]*\bnot found\b`)
	responseReferenceHint      = regexp.MustCompile(`\bresp_|previous`)
)

// ClassifyPreviousResponseMismatch examines an error response, in which upstreams
// describe the problem in many ways.
func ClassifyPreviousResponseMismatch(failure *OperationError) PreviousResponseMismatch {
	if failure.Kind != FailureProtocol || failure.Head.Status != 400 && failure.Head.Status != 404 {
		return MismatchNone
	}
	details := responsesErrorDetails(failure.Protocol)
	code, _ := details.String("code")
	param, _ := details.String("param")
	message, _ := details.String("message")
	// Non-Unicode JS regexps fold ASCII letters only for these patterns.
	message = strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, message)
	mentions := param == "previous_response_id" || previousResponseMention.MatchString(message)
	switch {
	case mentions && (code == "unsupported_parameter" || unsupportedMessage.MatchString(message)):
		return MismatchUnsupported
	case code == "previous_response_not_found",
		param == "previous_response_id",
		mentions && mismatchKeyword.MatchString(message),
		notFoundWithResponseObject.MatchString(message) && responseReferenceHint.MatchString(message):
		return MismatchNotFound
	}
	return MismatchNone
}

// ResponsesErrorCode returns the code of an error in the format of the protocol,
// or "".
func ResponsesErrorCode(failure *OperationError) string {
	if failure.Kind != FailureProtocol {
		return ""
	}
	code, _ := responsesErrorDetails(failure.Protocol).String("code")
	return code
}

func responsesErrorDetails(body jsonx.Value) *jsonx.Object {
	details, _ := body.(*jsonx.Object)
	if common.IsOpenAIErrorBody(body) {
		details, _ = details.Object("error")
	}
	return details
}
