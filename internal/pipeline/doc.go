// Package pipeline is the execution framework of every data-plane route and
// upstream. A pipeline is a list of steps that ends in a tail; a request record
// travels inwards through them and a response record travels back out.
//
// # Records and keys
//
// Requests and responses are [Record] values: immutable, ordered maps from
// string keys to arbitrary values. Go code reads and writes them through typed
// keys, while plugins may use names that the host has never heard of:
//
//	var Payload = pipeline.NewKey[*jsonx.Object]("payload")
//
//	payload := Payload.Get(req)                 // required key
//	started, ok := DialStartedAt.Lookup(res)    // optional key
//	req = req.With(Payload.Of(next)).Without(Account)
//
// With and Without copy, so a stage may reuse the request it received for
// several calls. Values are shared: never modify one that has been handed on.
//
// # Defining a graph
//
// [DefineStep], [DefineTerminal], [DefineBranch], [Branch.Bind] and [Compose]
// report invalid definitions, and [Compile] checks how keys flow through
// everything reachable from a pipeline. The Must variants suit package-level
// variables. Definitions are immutable and can be shared. Pipelines that refer
// to each other need a [BranchTarget] with Resolve and must be built inside a
// function, since Go rejects initialization cycles between package variables.
//
// # Executing
//
// A stage receives the context of its call, the request and a scope. The scope
// type states what the stage can do: a [StepScope] has Next, a [BranchScope] has
// To, and a terminal gets a plain [StageScope]. Each of them starts a [Call]
// that runs concurrently. The usual step is
//
//	res, err := scope.Next(req.With(Payload.Of(payload))).Wait()
//	if err != nil {
//		return pipeline.Record{}, err
//	}
//	return res.With(Response.Of(wrapped)), nil
//
// Returned errors stand for unexpected failures and end the call. Failures that
// other stages handle travel as [Result] values inside the response. A Go panic
// in a stage, producer or worker becomes the error of that call as a
// [PanicError].
//
// When a stage returns it may still hold one completed Next or To call, whose
// response it is passing on. Every other call must have been cancelled or moved
// into a stream or [DetachedScope]. Returning without a continuation requires
// ShortCircuit. [StepScope.NextWithOptions] and [BranchScope.ToWithOptions]
// can override services for one subtree if the stage declares [ServiceSpec]
// with a Provides marker.
//
// Contexts inherit cancellation from their caller or an explicit Signal. Moving
// custody preserves this relationship. context.Cause gives [ErrAborted] for an
// explicit cancel. A completed call keeps its context alive, because a stream in
// its response still depends on it.
//
// # Streams and custody
//
// A [Stream] has exactly one owner at any time. It moves along when a record
// containing it is handed to another stage, and whoever holds it last must read
// it to the end or discard it. Streams nested inside another value are found
// through [Carrier]. Declare them on each new result with [OkCarrying] or
// [CarryResources].
//
// The producer of a stream runs only while someone reads, and always to its end:
// discarding a stream that has been read lets the producer continue in the
// background with its items dropped. Cancel the call first, so that the producer
// sees its context ended and stops early.
//
// # Logging
//
// [StageScope.Log] writes entries under the name of the stage:
//
//	scope.Log().Warn("retrying", pipeline.F("status", 401), pipeline.F("attempt", 2))
//
// Fields keep their order. Secrets are replaced before an entry reaches the sink
// of the host, which by default prints in the format of the JavaScript console.
//
// # Assertion mode
//
// Under go test a host also verifies that records match the declared keys and
// that nested streams are declared. See [AssertionMode].
package pipeline
