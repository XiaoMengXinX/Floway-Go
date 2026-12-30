package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const handshakeFallbackCooldown = 300000 * time.Millisecond

// The downstream pipelines of [NewResponsesSessionBranch].
const (
	SessionEdgeHTTP = "http"
	SessionEdgeWS   = "ws"
)

func (s *UpstreamServices) sessionTime() time.Time {
	if s.SessionNow != nil {
		return s.SessionNow()
	}
	return time.Now()
}

// SessionInput is what the options of [NewResponsesSessionBranch] can depend on.
type SessionInput struct {
	Upstream *shared.UpstreamSnapshot
	Model    shared.Model
	Extra    pipeline.Record // see BuildInput
}

// ResponsesSessionOptions configures [NewResponsesSessionBranch].
type ResponsesSessionOptions struct {
	Name  string
	Needs pipeline.Spec // more keys for the functions
	// RetentionSeconds returns for how long the upstream stores responses. They
	// are not remembered unless it is positive.
	RetentionSeconds func(SessionInput) (float64, error)
	// ScopeKey returns a text that differs between endpoints or accounts that do
	// not share stored responses.
	ScopeKey func(SessionInput) (string, error)
	// WebSocketEnabled reports whether the upstream is to be used by WebSocket.
	WebSocketEnabled func(SessionInput) (bool, error)
}

// ResponsesConnectionState is what is remembered about the last response on a
// WebSocket, which the upstream can continue on the same connection even if it
// does not store responses.
type ResponsesConnectionState struct {
	UpstreamModelID  string
	RequestPropsHash string
	PrefixHash       string
	PrefixLength     int
	ResponseID       string
	Durable          bool // the response is also in the session store
}

// NewResponsesSessionBranch returns a branch that sends an OpenAI Responses
// request by WebSocket or HTTP. If the upstream knows a response to the beginning
// of the conversation, only the items after it are sent. All attempts that fail
// for a reason other than the request itself fall back to a more robust one.
func NewResponsesSessionBranch(options ResponsesSessionOptions) *pipeline.Branch {
	return pipeline.MustBranch(sessionDef(options))
}

func sessionDef(options ResponsesSessionOptions) pipeline.BranchDef {
	response := pipeline.Edge{Needs: pipeline.Spec{Response.Required()}, Provides: pipeline.Spec{Response.Required()}}
	return pipeline.BranchDef{
		Name:         options.Name,
		Request:      UpstreamOpenAIResponsesRequest.With(options.Needs...),
		ShortCircuit: response.Provides,
		Edges: []pipeline.BranchEdge{
			{
				Name:     SessionEdgeWS,
				Request:  pipeline.Edge{Provides: pipeline.Spec{Payload.Required(), OutboundWSConnectionKey.Required()}},
				Response: response,
			},
			{Name: SessionEdgeHTTP, Request: pipeline.Edge{Provides: pipeline.Spec{Payload.Required()}}, Response: response},
		},
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.BranchScope) (pipeline.Record, error) {
			t := &sessionTurn{ctx: ctx, scope: scope, req: req, services: ServicesOf(scope)}
			if Action.Get(req) != ActionGenerate {
				return scope.To(SessionEdgeHTTP, req).Wait()
			}
			return t.run(options)
		},
	}
}

// sessionTurn is one request.
type sessionTurn struct {
	ctx      context.Context
	scope    *pipeline.BranchScope
	req      pipeline.Record
	services *UpstreamServices

	upstream      *shared.UpstreamSnapshot
	modelID       string
	payload       *jsonx.Object
	input         []*jsonx.Object
	retention     float64
	scopeKey      string
	connectionKey string
	externalState bool // the client refers to stored state itself

	// Results that are computed at most once.
	seed      *openairesponses.HistoryState
	prefixes  *PrefixScan
	propsHash string
	stored    *continuation
	lookedUp  bool

	invalidated   []string // response IDs that the upstream has refused
	suppressWrite bool
}

// continuation is a stored response that a request can continue.
type continuation struct {
	splitIndex int
	prefixHash string
	responseID string
	durable    bool
}

// attempt is an answer from one of the edges.
type attempt struct {
	call         *pipeline.Call
	response     pipeline.Record
	failure      *OperationError // nil if successful
	continued    *continuation   // nil if the request was complete
	viaWebSocket bool
}

func (t *sessionTurn) run(options ResponsesSessionOptions) (pipeline.Record, error) {
	t.upstream, t.payload = Upstream.Get(t.req), ObjectPayload.Get(t.req)
	model := RequestModel.Get(t.req)
	t.modelID, _ = model.String("upstreamModelId")
	input := SessionInput{t.upstream, model, t.req.Project(options.Needs)}
	var err error
	if t.retention, err = options.RetentionSeconds(input); err != nil {
		return pipeline.Record{}, err
	}
	useWebSocket := false
	if t.services.WebSocket != nil {
		if useWebSocket, err = options.WebSocketEnabled(input); err != nil {
			return pipeline.Record{}, err
		}
		useWebSocket = useWebSocket && t.payload.Field("background") != true
	}
	if !useWebSocket && (t.services.ResponsesSession == nil || t.retention <= 0) {
		return t.scope.To(SessionEdgeHTTP, t.req).Wait()
	}
	if t.scopeKey, err = options.ScopeKey(input); err != nil {
		return pipeline.Record{}, err
	}
	t.connectionKey = common.JSONText(jsonx.NewArray(t.upstream.ID, jsonx.Int(t.upstream.Version), t.scopeKey))
	t.externalState = slices.ContainsFunc([]string{"previous_response_id", "conversation", "prompt"}, func(key string) bool {
		value := t.payload.Field(key)
		return value != jsonx.Undefined && value != nil
	})
	items, _ := t.payload.Array("input")
	for _, item := range items.All() {
		object, _ := item.(*jsonx.Object)
		t.input = append(t.input, object)
	}

	final, err := t.exchange(useWebSocket)
	if err != nil {
		return pipeline.Record{}, err
	}
	if final.failure != nil || t.services.AttemptRetention != nil && t.services.AttemptRetention.ForegroundAborted() {
		return final.response, nil
	}
	return t.remember(final)
}

func (t *sessionTurn) canRead() bool {
	return !t.externalState && len(t.input) > 0 && t.services.ResponsesSession != nil
}

// exchange tries the WebSocket and a new WebSocket before HTTP.
func (t *sessionTurn) exchange(useWebSocket bool) (*attempt, error) {
	if !useWebSocket || t.services.WebSocket.IsHTTPFallbackCoolingDown(t.connectionKey) {
		return t.tryHTTP(useWebSocket)
	}
	continued, err := t.initialContinuation()
	if err != nil {
		return nil, err
	}
	final, reconnect, err := t.tryWebSocket(continued, true)
	if err != nil || final != nil {
		return final, err
	}
	if reconnect {
		continued, err := t.storedContinuation()
		if err != nil {
			return nil, err
		}
		if final, _, err = t.tryWebSocket(continued, false); err != nil || final != nil {
			return final, err
		}
	}
	return t.tryHTTP(true)
}

func (t *sessionTurn) send(edge string, continued *continuation) (*attempt, error) {
	if t.ctx.Err() != nil {
		return t.aborted(), nil
	}
	req := t.req
	if continued != nil {
		payload := t.payload.ShallowCopy()
		payload.Set("previous_response_id", continued.responseID)
		rest := jsonx.NewArray()
		for _, item := range t.input[continued.splitIndex:] {
			rest.Append(item)
		}
		payload.Set("input", rest)
		req = req.With(ObjectPayload.Of(payload))
	}
	if edge == SessionEdgeWS {
		req = req.With(OutboundWSConnectionKey.Of(t.connectionKey))
	}
	call := t.scope.To(edge, req)
	response, err := call.Wait()
	if err != nil {
		return nil, err
	}
	return &attempt{
		call: call, response: response, failure: OperationErrorOf(Response.Get(response)),
		continued: continued, viaWebSocket: edge == SessionEdgeWS,
	}, nil
}

func (t *sessionTurn) aborted() *attempt {
	result := AbortedErrorResult(t.ctx, nil)
	return &attempt{response: pipeline.NewRecord(Response.Of(result)), failure: OperationErrorOf(result)}
}

// tryHTTP continues a stored response if there is one, and otherwise, or if that
// does not work, sends the complete request.
func (t *sessionTurn) tryHTTP(retryServerErrors bool) (*attempt, error) {
	continued, err := t.storedContinuation()
	if err != nil {
		return nil, err
	}
	if continued != nil {
		a, err := t.send(SessionEdgeHTTP, continued)
		if err != nil || a.failure == nil || t.ctx.Err() != nil {
			return a, err
		}
		mismatch := ClassifyPreviousResponseMismatch(a.failure)
		if mismatch == MismatchNone && !(retryServerErrors && isServerError(a.failure)) {
			return a, nil
		}
		if err := t.scope.Cancel(a.call); err != nil {
			return nil, err
		}
		if mismatch != MismatchNone {
			if err := t.invalidate(continued, mismatch); err != nil {
				return nil, err
			}
		}
	}
	return t.send(SessionEdgeHTTP, nil)
}

func isServerError(failure *OperationError) bool {
	return (failure.Kind == FailureProtocol || failure.Kind == FailureRaw) && failure.Head.Status >= 500
}

// tryWebSocket returns nil if another way has to be tried: a new WebSocket if
// reconnect is set, else HTTP.
func (t *sessionTurn) tryWebSocket(continued *continuation, mayReconnect bool) (final *attempt, reconnect bool, err error) {
	a, err := t.send(SessionEdgeWS, continued)
	if err != nil || a.failure == nil || t.ctx.Err() != nil {
		return a, false, err
	}
	service := t.services.WebSocket
	class, mismatch := classifyWebSocketFailure(a.failure, continued != nil)
	if class == wsFinal {
		if mayReconnect && continued != nil {
			service.ClearState(t.connectionKey)
		}
		return a, false, nil
	}
	if err := t.scope.Cancel(a.call); err != nil {
		return nil, false, err
	}
	switch class {
	case wsMismatch:
		if err := t.invalidate(continued, mismatch); err != nil {
			return nil, false, err
		}
		return t.tryWebSocket(nil, mayReconnect)
	case wsMessageTooLarge:
		return nil, false, nil
	}
	service.DiscardActive(t.connectionKey, CloseReason(class))
	if class == wsHandshakeRejected {
		service.MarkHTTPFallbackCooldown(t.connectionKey, handshakeFallbackCooldown)
	}
	if t.ctx.Err() != nil {
		return t.aborted(), false, nil
	}
	return nil, mayReconnect && (class == wsStaleConnection || class == wsConnectionLimit), nil
}

// wsFailureClass says how to go on after a failed attempt. It is also the reason
// given for closing the connection.
type wsFailureClass string

const (
	wsFinal             wsFailureClass = "final" // the client gets the failure
	wsHandshakeRejected wsFailureClass = "handshake_rejected"
	wsStaleConnection   wsFailureClass = "stale_connection"
	wsMessageTooLarge   wsFailureClass = "message_too_large"
	wsTransportFallback wsFailureClass = "ws_transport_fallback"
	wsConnectionLimit   wsFailureClass = "connection_limit"
	wsMismatch          wsFailureClass = "previous_response_mismatch"
	wsServerError       wsFailureClass = "server_5xx"
)

func classifyWebSocketFailure(failure *OperationError, continued bool) (wsFailureClass, PreviousResponseMismatch) {
	switch failure.Kind {
	case FailureAborted:
		return wsFinal, MismatchNone
	case FailureTransport:
		switch failure.Cause.(type) {
		case *httpx.UpgradeRejectedError:
			return wsHandshakeRejected, MismatchNone
		case *WebSocketStaleConnectionError:
			return wsStaleConnection, MismatchNone
		case *WebSocketMessageTooLargeError:
			return wsMessageTooLarge, MismatchNone
		}
		return wsTransportFallback, MismatchNone
	}
	switch code := ResponsesErrorCode(failure); {
	case code == "websocket_connection_limit_reached":
		return wsConnectionLimit, MismatchNone
	case code == "websocket_message_too_large":
		return wsMessageTooLarge, MismatchNone
	case failure.Head.Status == 429:
		return wsFinal, MismatchNone
	}
	if continued {
		if mismatch := ClassifyPreviousResponseMismatch(failure); mismatch != MismatchNone {
			return wsMismatch, mismatch
		}
	}
	if failure.Head.Status >= 500 {
		return wsServerError, MismatchNone
	}
	return wsFinal, MismatchNone
}

// invalidate forgets a response that the upstream does not continue.
func (t *sessionTurn) invalidate(continued *continuation, mismatch PreviousResponseMismatch) error {
	t.invalidated = append(t.invalidated, continued.responseID)
	if t.services.WebSocket != nil {
		t.services.WebSocket.ClearState(t.connectionKey)
	}
	if mismatch == MismatchUnsupported {
		t.suppressWrite = true
	}
	if !continued.durable {
		return nil
	}
	if t.services.ResponsesSession == nil {
		return errors.New("Durable continuation requires UpstreamServices.responsesSession")
	}
	_, err := t.services.ResponsesSession.DeleteAncestors(context.WithoutCancel(t.ctx), t.upstream.ID, continued.prefixHash)
	return err
}

func (t *sessionTurn) hasher() openairesponses.Hasher {
	return t.services.ResponsesSession.PrefixHasher()
}

func (t *sessionTurn) scan() (*PrefixScan, error) {
	if t.prefixes == nil {
		seed, err := ResponsesPrefixSeed(t.hasher(), t.scopeKey, t.modelID)
		if err != nil {
			return nil, err
		}
		scan, err := ScanResponsesPrefixes(t.hasher(), seed, t.input)
		if err != nil {
			return nil, err
		}
		t.seed, t.prefixes = seed, &scan
	}
	return t.prefixes, nil
}

func (t *sessionTurn) requestPropsHash() (hash string, err error) {
	if t.propsHash == "" {
		t.propsHash, err = ResponsesRequestPropsHash(t.hasher(), t.payload)
	}
	return t.propsHash, err
}

// initialContinuation prefers the last response on the connection unless a stored
// one covers more of the input.
func (t *sessionTurn) initialContinuation() (*continuation, error) {
	last, err := t.connectionContinuation()
	if err != nil {
		return nil, err
	}
	if last == nil {
		return t.storedContinuation()
	}
	scan, err := t.scan()
	if err != nil {
		return nil, err
	}
	if t.retention <= 0 || len(scan.Candidates) == 0 || last.splitIndex >= scan.Candidates[0].SplitIndex {
		return last, nil
	}
	stored, err := t.storedContinuation()
	if err != nil {
		return nil, err
	}
	if stored != nil && stored.splitIndex > last.splitIndex {
		return stored, nil
	}
	return last, nil
}

func (t *sessionTurn) connectionContinuation() (*continuation, error) {
	if !t.canRead() {
		return nil, nil
	}
	state, ok := t.services.WebSocket.PeekState(t.connectionKey).(*ResponsesConnectionState)
	if !ok || state.UpstreamModelID != t.modelID {
		return nil, nil
	}
	propsHash, err := t.requestPropsHash()
	if err != nil || state.RequestPropsHash != propsHash {
		return nil, err
	}
	scan, err := t.scan()
	if err != nil {
		return nil, err
	}
	found := &continuation{prefixHash: state.PrefixHash, responseID: state.ResponseID, durable: state.Durable}
	for _, candidate := range scan.Candidates {
		if candidate.PrefixHash == state.PrefixHash {
			found.splitIndex = candidate.SplitIndex
			return found, nil
		}
	}
	// An interrupted response need not end where a candidate does.
	if state.PrefixLength <= 0 || state.PrefixLength >= len(t.input) {
		return nil, nil
	}
	seed, start := t.seed, 0
	if state.PrefixLength >= scan.HashedThrough {
		seed, start = scan.State, scan.HashedThrough
	}
	prefix, err := seed.Advance(t.hasher(), t.input[start:state.PrefixLength])
	if err != nil {
		return nil, err
	}
	hash, err := prefix.Finalize(t.hasher())
	if err != nil || hash != state.PrefixHash {
		return nil, err
	}
	found.splitIndex = state.PrefixLength
	return found, nil
}

// storedContinuation looks into the session store once. The result is nil if the
// upstream has refused it already.
func (t *sessionTurn) storedContinuation() (*continuation, error) {
	if !t.canRead() || t.retention <= 0 {
		return nil, nil
	}
	if !t.lookedUp {
		found, err := t.lookUp()
		if err != nil {
			return nil, err
		}
		t.stored, t.lookedUp = found, true
	}
	if t.stored != nil && slices.Contains(t.invalidated, t.stored.responseID) {
		return nil, nil
	}
	return t.stored, nil
}

func (t *sessionTurn) lookUp() (*continuation, error) {
	scan, err := t.scan()
	if err != nil || len(scan.Candidates) == 0 {
		return nil, err
	}
	hashes := make([]string, len(scan.Candidates))
	for i, candidate := range scan.Candidates {
		hashes[i] = candidate.PrefixHash
	}
	record, err := t.services.ResponsesSession.LookupLongestPrefix(t.ctx, t.upstream.ID, hashes, float64(t.services.sessionTime().UnixMilli()))
	if err != nil || record == nil {
		return nil, err
	}
	i := slices.Index(hashes, record.PrefixHash)
	if i < 0 {
		return nil, errors.New(`Upstream responses session store returned unmatched prefixHash "` + record.PrefixHash + `"`)
	}
	return &continuation{scan.Candidates[i].SplitIndex, record.PrefixHash, record.ResponseID, true}, nil
}

// remember arranges that the response can be continued.
func (t *sessionTurn) remember(final *attempt) (pipeline.Record, error) {
	if t.externalState || t.payload.Field("truncation") == "auto" || t.payload.Field("background") == true ||
		t.services.ResponsesSession == nil || t.suppressWrite {
		return final.response, nil
	}
	w := &sessionWriter{
		attemptRetention: t.services.AttemptRetention,
		session:          t.services.ResponsesSession, now: t.services.sessionTime, socket: t.services.WebSocket,
		upstreamID: t.upstream.ID, modelID: t.modelID, connectionKey: t.connectionKey, retention: t.retention,
		inputLength: len(t.input),
		storable:    t.retention > 0 && t.payload.Field("store") != false,
	}
	if final.viaWebSocket {
		w.generation, w.connected = w.socket.ActiveGeneration(t.connectionKey)
	}
	if !w.connected && !w.storable {
		return final.response, nil
	}
	scan, err := t.scan()
	if err != nil {
		return pipeline.Record{}, err
	}
	w.seed = t.seed
	if w.afterInput, err = scan.State.Advance(t.hasher(), t.input[scan.HashedThrough:]); err != nil {
		return pipeline.Record{}, err
	}
	if w.connected {
		if w.propsHash, err = t.requestPropsHash(); err != nil {
			return pipeline.Record{}, err
		}
	}
	if final.continued != nil {
		w.parentHash = &final.continued.prefixHash
	}
	w.compacting = slices.ContainsFunc(t.input, func(item *jsonx.Object) bool { return item.Field("type") == "compaction_trigger" })

	result := Response.Get(final.response).Value
	source, _ := pipeline.AsStream[*jsonx.Object](result.Body)
	body, err := w.wrap(t.scope, source)
	if err != nil {
		return pipeline.Record{}, err
	}
	return final.response.With(Response.Of(OperationOK(result.Head, body))), nil
}

// sessionWriter records a response when it ends. It outlives the request and must
// not hold the payload.
type sessionWriter struct {
	attemptRetention AttemptRetention
	now              func() time.Time
	session          ResponsesSessionStore
	socket           UpstreamWebSocketService
	upstreamID       string
	modelID          string
	connectionKey    string
	retention        float64
	propsHash        string
	parentHash       *string

	storable   bool  // in the session store
	connected  bool  // as the state of the connection
	generation int64 // of the connection

	seed        *openairesponses.HistoryState
	afterInput  *openairesponses.HistoryState
	inputLength int
	compacting  bool // the request asks for a compaction
}

func (w *sessionWriter) wrap(scope *pipeline.BranchScope, source pipeline.Stream[*jsonx.Object]) (pipeline.Stream[*jsonx.Object], error) {
	return pipeline.NewStream(&scope.StageScope, pipeline.StreamOptions{MoveResources: []pipeline.Resource{source}},
		func(ctx context.Context, scope *pipeline.StageScope, yield pipeline.Yield[*jsonx.Object]) (err error) {
			reader, err := source.Open(scope)
			if err != nil {
				return err
			}
			defer discardReader(reader, &err)
			written := false
			for item, err := range reader.All() {
				if err != nil {
					return err
				}
				if item.Err != nil {
					yield.Err(item.Err)
					return nil
				}
				if !written && (w.attemptRetention == nil || !w.attemptRetention.ForegroundAborted()) {
					if written, err = w.write(ctx, item.Value); err != nil {
						return err
					}
				}
				yield.Ok(item.Value)
			}
			return nil
		})
}

// write records the outcome if event is the end of the response.
func (w *sessionWriter) write(ctx context.Context, event *jsonx.Object) (ended bool, err error) {
	switch eventType, _ := event.String("type"); eventType {
	case "response.completed":
		response, err := common.ReadableObject(event.Field("response"), "id")
		if err != nil {
			return true, err
		}
		chain, err := w.completedChain(response)
		if err != nil {
			return true, err
		}
		if chain == nil {
			w.setState(nil)
			return true, nil
		}
		durable := w.storable && response.Field("store") != false
		w.setState(chain.connectionState(w, durable))
		if !durable {
			return true, nil
		}
		return true, w.session.Upsert(context.WithoutCancel(ctx), ResponsesSessionRecord{
			UpstreamID: w.upstreamID, PrefixHash: chain.hash, ResponseID: chain.responseID, ParentPrefixHash: chain.parentHash,
			ExpiresAt: ResponsesExpiresAt(float64(w.now().UnixMilli()), w.retention),
		})
	case "response.incomplete":
		if !w.connected {
			return true, nil
		}
		response, err := common.ReadableObject(event.Field("response"), "incomplete_details")
		if err != nil {
			return true, err
		}
		var chain *prefixChain
		if details, _ := response.Object("incomplete_details"); !w.compacting && details.Field("reason") == "interrupted" {
			if chain, err = w.interruptedChain(response); err != nil {
				return true, err
			}
		}
		if chain == nil {
			w.setState(nil)
		} else {
			w.setState(chain.connectionState(w, false))
		}
		return true, nil
	case "response.failed", "error":
		w.setState(nil)
		return true, nil
	}
	return false, nil
}

// setState replaces the state of the connection, or clears it if state is nil.
func (w *sessionWriter) setState(state *ResponsesConnectionState) {
	switch {
	case !w.connected:
	case state == nil:
		w.socket.ClearState(w.connectionKey)
	default:
		w.socket.SetState(w.generation, state)
	}
}

// prefixChain describes the conversation up to and including a response.
type prefixChain struct {
	responseID string
	hash       string
	length     int
	parentHash *string
}

func (c *prefixChain) connectionState(w *sessionWriter, durable bool) *ResponsesConnectionState {
	return &ResponsesConnectionState{
		UpstreamModelID: w.modelID, RequestPropsHash: w.propsHash, PrefixHash: c.hash, PrefixLength: c.length,
		ResponseID: c.responseID, Durable: durable,
	}
}

// completedChain returns nil if clients cannot repeat the output in a way that is
// recognized.
func (w *sessionWriter) completedChain(response *jsonx.Object) (*prefixChain, error) {
	id, output, err := replayableOutput(response)
	if err != nil || id == "" || len(output) == 0 || !openairesponses.IsOutputBoundaryItem(output[len(output)-1]) {
		return nil, err
	}
	isReasoning := func(item *jsonx.Object) bool { return item.Field("type") == "reasoning" }
	if !slices.ContainsFunc(output, func(item *jsonx.Object) bool { return !isReasoning(item) }) {
		return nil, nil
	}
	compaction := LastCompactionIndex(output)
	if compaction < 0 {
		if w.compacting {
			return nil, nil
		}
		return w.chainAfterInput(id, output)
	}
	for _, item := range output[:compaction] {
		isUserMessage := item.Field("type") == "message" && item.Field("role") == "user"
		if !isReasoning(item) && !isUserMessage && !openairesponses.IsCompactionItem(item) {
			return nil, nil
		}
	}
	// The output replaces the conversation.
	return w.chain(id, w.seed, output, len(output), nil)
}

// interruptedChain accepts any output, since the state of the connection does not
// depend on what the client makes of it.
func (w *sessionWriter) interruptedChain(response *jsonx.Object) (*prefixChain, error) {
	id, output, err := replayableOutput(response)
	if err != nil || id == "" || LastCompactionIndex(output) >= 0 {
		return nil, err
	}
	return w.chainAfterInput(id, output)
}

func (w *sessionWriter) chainAfterInput(id string, output []*jsonx.Object) (*prefixChain, error) {
	return w.chain(id, w.afterInput, output, w.inputLength+len(output), w.parentHash)
}

func (w *sessionWriter) chain(id string, start *openairesponses.HistoryState, output []*jsonx.Object, length int, parentHash *string) (*prefixChain, error) {
	hasher := w.session.PrefixHasher()
	state, err := start.Advance(hasher, output)
	if err != nil {
		return nil, err
	}
	hash, err := state.Finalize(hasher)
	if err != nil {
		return nil, err
	}
	return &prefixChain{id, hash, length, parentHash}, nil
}

// replayableOutput returns the ID and output of a response. The ID is empty if
// the response cannot be continued.
func replayableOutput(response *jsonx.Object) (id string, output []*jsonx.Object, err error) {
	if id, _ = response.String("id"); id == "" {
		return "", nil, nil
	}
	var items []jsonx.Value
	switch value := response.Field("output").(type) {
	case *jsonx.Array:
		items = value.Items()
	case string:
		// The first code point fails the history item's property check.
		if value != "" {
			first, _ := jsonx.CutUTF16(value, 1)
			items = []jsonx.Value{first}
		}
	default:
		return "", nil, jsonx.TypeErrorf("output is not iterable")
	}
	output, ok, err := ReplayableInputItems(items)
	if err != nil || !ok {
		return "", nil, err
	}
	return id, output, nil
}
