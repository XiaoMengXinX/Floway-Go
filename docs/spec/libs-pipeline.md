# libs/pipeline behavior specification

The corresponding Go package is `internal/pipeline`. See [libs-pipeline-usage.md](libs-pipeline-usage.md) for consumer usage and dynamic plugin composition requirements.

This module executes all data-plane routes and upstreams. A pipeline consists of steps followed by a tail. Requests travel inward and responses travel outward. The framework handles composition and static graph validation, stage scheduling, custody (linear ownership) of Resources and calls, and cancellation and background tasks.

Section 1 covers constraints guaranteed only by the reference TypeScript type system without runtime checks. The remaining sections describe runtime behavior.

## 0. Terminology and overview

| Term | Meaning |
|---|---|
| Space | Vocabulary of request and response keys with a services type. At runtime it is just an identity token |
| stage | A step, branch, or terminal |
| step | Has exactly one downstream (`scope.next`) |
| branch | Has multiple named or dynamic downstream pipelines (`scope.to.<key>`) and becomes a tail when bound via `.to(targets)` |
| terminal | A tail with no downstream |
| pipeline tail | Another pipeline used directly as the final entry |
| call | A child execution returned by `next`, `to.<key>`, or `run`. It serves as both a result handle and the identity for cancellation and custody |
| continuation | The single completed `next`/`to` call still held when a stage returns normally. Its response is treated as the one this stage hands upstream |
| Resource | A linear custody handle with exactly one owner scope at a time. `Stream` is its only public form |
| host scope | Root scope created by an HTTP/WebSocket host |
| child scope | Scope attached when a Resource is created, where the Stream producer runs |
| panic | `throw`. Expected failures and aborts travel as `Result` values without using `throw` |

### 0.1 Cross-module dependencies

This module has no dependencies on other workspace modules. `src/core/` is independent of the outer `Result`, `Stream`, `Secret`, headers, log redaction, and environment detection.

### 0.2 JavaScript platform behavior relied upon

| Behavior | Effect |
|---|---|
| `Map` and `Set` enumerate in insertion order, `Object.keys` in own-property order | Determines which key graph validation and contract checks report first. Go specs must use ordered lists |
| `WeakMap`/`WeakSet` use object identity | Handle recognition, carry declarations, and secret recognition |
| `Object.is` | Tests for unchanged values in assertion mode. `NaN` equals `NaN`, `0` differs from `-0`, and objects compare by identity |
| Async functions run synchronously until the first `await` | The child stage's synchronous prefix runs before `next()` returns. See 4.2 |
| `String.prototype.toLowerCase` | Header names compare using Unicode lowercase mapping, so U+212A (Kelvin sign) matches `k` |
| `String.prototype.trim` | Whitespace check for pipeline names, including U+00A0 |
| Web `Headers` enumeration | Names are lowercase and sorted by name, duplicate values join with `, `, and leading and trailing HTTP whitespace is stripped from values |
| `AbortController.abort()` without arguments | The reason is a `DOMException` with name `AbortError` and message `This operation was aborted` |
| `console.debug/info/warn/error` | Default log sink. In Node the first two write to stdout and the last two to stderr |

## 1. Compile-time constraints (TypeScript type system)

The reference type checker rejects code that violates these constraints at compile time. There are no direct runtime equivalents. The last column identifies cases that `compile` or assertion mode can still detect.

| Constraint | Rule | Runtime substitute |
|---|---|---|
| Key value types | Stage slot types must be compatible with the corresponding Space key types, contravariant for reads and covariant for writes | None |
| Key membership | Every request/response key a stage touches must belong to the union of the composed Spaces. `compose` can use only existing request/response keys | None. `compile` checks only key flow and knows nothing about Space keys |
| Disjoint Spaces | Composed Spaces must have disjoint keys in each of the request and response directions | Checks only for duplicate Space tokens |
| services | A pipeline requires the intersection of all Space services. It must satisfy each stage's declared services, and services supplied to `run` must satisfy that type | None |
| Service reads | A step or branch may declare a read marker directly or as `needs`. Branch reads include requirements of every bound target. The Space must cover them even after narrowing and static or dynamic binding. Declaring `provides` never satisfies downstream reads | None |
| Service writes | The `provides` type must be an object with a nonempty set of string keys. Reject `any`, `unknown` and nonobjects. Keys and values must fit the Space. Each call can override a subset of declared keys. With no declaration, only `signal` is available | Check for the presence of the declaration on every override |
| Separate request and response namespaces | The same key can have different types in the two directions | Key flows are computed separately |
| Handoff types | In the object passed to `next`, unconsumed needs retain their types, provides use their new types, and consumed keys must be absent unless provided again | Handoff checks in assertion mode |
| open-set passthrough | Incoming stage requests and responses carry a phantom marker. Downstream and upstream handoffs must spread the original object to prevent silently dropping undeclared keys | Handoff checks in assertion mode |
| shortCircuit | Only a stage declaring `shortCircuit` may return a response without a passthrough marker from execute | Enforced at runtime in all modes |
| Exact optional keys | Optional keys must be absent or have a value. Explicit `undefined` is invalid | None. Runtime checks use key presence, so explicit `undefined` counts as present |
| Scope capabilities | Terminal scopes lack both `next` and `to`. Steps have only `next` and branches only `to` | Corresponding properties are absent |
| Dynamic branch targets | The type of `scope.to[key]` includes undefined, requiring a caller check | Property is absent |
| Branch target compatibility | The source request plus edge provides must satisfy the target pipeline request. Its response must cover edge needs | `compile` |
| `Pipeline` variance | Contravariant request and services, covariant response | None |
| `CompiledPipeline` variance | Invariant request, so `run` requires an exact request key set | Assertion mode checks the request key set |
| Marker generics | Omitting type arguments to `required()`, `optional()`, or `service()` yields `MissingTypeArg` and subsequent assignment fails | None |
| `Result<T, never>` | An error type of `never` leaves only the `Ok` variant | None |

Using dynamic string-keyed records for Go requests and responses loses all protections marked “None” above. Implement graph validation in `compile` in full because plugin diagnostics also expose its messages to administrators. Enable assertion mode in `go test` to compensate for lost type guarantees.

## 2. Data types

### 2.1 Specs and graphs

| Type | Fields and meaning |
|---|---|
| slot presence | `required` or `optional`. JavaScript stage declarations call `required()`/`optional()` to obtain marker objects. Request and response specs in `compose` use the function references `required`/`optional` directly. Mixing forms is an error |
| NormalizedSpec | Ordered map from keys to presence in declaration order |
| direction edge | `needs` (spec), `provides` (spec), `consumes` (deduplicated key list in first-occurrence order). All default to empty |
| StepInternal | `name`, `request` edge, `response` edge, `shortCircuit` (spec or null), `execute` |
| TerminalInternal | `name`, `request` spec, `response` spec, `execute` |
| BranchInternal | `name`, `request` spec, `shortCircuit`, edges, `execute`. Edges are `named` (ordered map from edge names to edges) or `dynamic` (one edge shared by all targets) |
| branch edge | Only `provides` and `consumes` on the request side, a full direction edge on the response side |
| BoundBranch | BranchInternal plus `targets`, a map from keys to pipelines or thunks, or a factory returning that map (dynamic only) |
| PipelineInternal | `name`, `request` spec, `response` spec, `steps`, `tail` (terminal, branch, or pipeline) |
| CompiledPipelineInternal | Root pipeline plus a snapshot mapping each pipeline with a branch tail to its resolved target map |

Pipeline and stage definitions are immutable values shared across pipelines and invocations of `compile`. Resolution by `compile` belongs exclusively to that snapshot and never updates definitions.

### 2.2 Runtime

| Type | Fields and meaning |
|---|---|
| `Result<T, E>` | `{ok: true, value}` or `{ok: false, error}` |
| `LogEntry` | `level` (`debug`, `info`, `warn`, `error`), `stage`, `message`, optional `fields`, optional `error` |
| `HttpHeaders` | Ordered list of `[name, value]` pairs with string or `Secret<string>` values |
| `BackgroundErrorSource` | `cancelled-call`, `resource-dispose`, `detached-worker` |
| `CancelNode` | Cancellation tree node, see 5 |
| `CallRecord` | `kind` (`step`, `branch`, `run`), cancel node, owner scope, `state` (`pending`, `fulfilled`, `rejected`), `cancelled` flag, set of Resources transferred with the response |
| `ScopeState` | Owner identity, held Resource set, active call set (in insertion order), `closed`, assertion flag, cancel node, background submission function, log sink |
| `CoreHostScopeOptions` | `signal`, `waitUntil(promise)`, `assertions`, optional `onBackgroundError(error, source)`, optional `onLog(entry)` |
| `HostScopeOptions` | As above without `assertions` |
| `RunCallOptions` | Optional `signal` |
| `CallOptions` | Optional `signal` and local `services` overrides |
| `DetachOptions` | Optional `moveCalls` and `moveResources` |
| `DetachedScope` | `open`, `discard` and `cancel` |
| `CreateStreamOptions` | Optional `moveResources`, `moveCalls`, `onDisposeUnopened` |

Scopes expose the following public members.

| Member | Host scope | Host child scope | Stage scope and its child scopes |
|---|---|---|---|
| `signal`, `open`, `discard`, `cancel`, `run` | Yes | Yes | Yes |
| `close`, `drainBackground` | Yes | No | No |
| `services`, `log`, `detach` | No | No | Yes |
| `next` or `to` | No | No | Steps have `next` and branches have `to`. Child scopes match their stage |

## 3. Definition, composition, and graph validation

All errors below are ordinary `Error` instances thrown synchronously at the call site. The `phase` field in graph vectors identifies the phase.

### 3.1 Defining stages

Steps and branches accept an omitted services declaration, a single read marker or an object with optional `needs` and `provides` markers. Empty objects and undefined members are valid. A null declaration, array, primitive or invalid standalone marker raises the services marker error below. An unknown object key raises `Unknown key "<key>" in <context>`. An invalid member raises `Invalid services.<key> marker in <context>; call service<S>()`. Go uses `ServiceSpec` and `Service()`. The zero value of the declaration field denotes omission. An explicitly null declaration uses a typed nil object. A present nil member in a dynamic object represents a null marker.

Checks run in a fixed order and throw on the first error.

- `defineStep` checks the services marker, request edge (needs, provides, consumes), response edge, then shortCircuit.
- `defineTerminal` checks the services marker, whether response is declared, request, then response.
- `defineBranch` checks the services marker, request, shortCircuit, whether `to` is an object, then each edge.
- Stage names undergo no validation and may be empty.

| Condition | Error text |
|---|---|
| Invalid services declaration | `Invalid services marker in <context>; call service<S>()` |
| Invalid slot marker | `Invalid slot marker for key "<key>" in <context>; call required<T>() or optional<T>()` |
| Terminal lacks a response | `Terminal "<name>" must declare response` |
| Branch `to` is missing or is not an object | `Branch "<name>" must declare to edges` |
| Named branch has no edges | `Named branch "<name>" must declare at least one edge` |
| Edge request declares needs (even if empty) | `Branch edge "<context>" must declare request needs at top-level branch.request` |

Context formats include `step "<name>".services`, `terminal "<name>".services`, `branch "<name>".services`, `step "<name>".request.needs` (also `.provides` and the `response` direction), `step "<name>".shortCircuit`, `terminal "<name>".request`, `.response`, `branch "<name>".request`, and `.shortCircuit`. Edges use `branch "<name>".to.<edge>.request` and `.response` followed by `.needs` or `.provides`. Dynamic edges use `branch "<name>".to(dynamic)` in place of `branch "<name>".to.<edge>`.

### 3.2 Binding branches

Each `branch.to(targets)` call returns a fresh tail. The original branch can be bound repeatedly. Checks run in this order.

1. If targets is a function, named branches report `Named branch "<name>".to() requires a targets object`. Dynamic branches accept it for evaluation during `compile`.
2. If targets is not an object, report `Branch "<name>".to() requires a targets object`.
3. Named branches check each declared edge for `Missing target for branch edge "<edge>" on branch "<name>"`.
4. Named branches check each supplied key for `Unexpected target "<key>" not declared on branch "<name>"`.
5. Each target must be a pipeline handle or function. Otherwise report `Target "<key>" on branch "<name>" must be a Pipeline or a thunk returning a Pipeline`.

Binding shallow-copies the targets object, so later mutations to the original leave the pipeline unchanged.

### 3.3 `compose`

Check these conditions in order.

| Condition | Error text |
|---|---|
| Name is not a string or is empty after trimming | `compose requires a non-empty pipeline name` |
| spaces is not a nonempty array | `Pipeline "<name>" spaces must be a non-empty array of Space tokens` |
| An element did not come from `defineSpace` | `Pipeline "<name>" spaces[<i>] is not a valid Space created by defineSpace` |
| Duplicate Space | `Pipeline "<name>" passes the same Space more than once in spaces` |
| Invalid request or response marker | `Invalid presence marker for key "<key>" in pipeline "<name>".request` (or `.response`) |
| stages is not a nonempty array | `Pipeline "<name>" stages must be a non-empty array ending with a terminal, bound branch, or pipeline` |

Then check every entry except the last from left to right. Each must be a step. Otherwise report the error for its actual type.

| Actual type | Error text |
|---|---|
| Terminal or bound branch | `Tail stage "<stage>" in pipeline "<name>" must be the final entry in stages` |
| Unbound branch | `Branch "<stage>" in pipeline "<name>" must be bound with .to(targets) as the final entry in stages` |
| pipeline | `Pipeline "<sub>" in pipeline "<name>" must be the final entry in stages` |
| Other | `Pipeline "<name>" stages[<i>] is not a valid step stage` |

The final entry must be a terminal, bound branch, or pipeline. Otherwise report the corresponding error below.

| Actual type | Error text |
|---|---|
| Unbound branch | `Branch "<stage>" in pipeline "<name>" must be bound with .to(targets)` |
| step | `Final stage "<stage>" in pipeline "<name>" must be a terminal, bound branch, or pipeline` |
| Other | `Pipeline "<name>" final stage must be a valid terminal, bound branch, or pipeline` |

`compose` does not check key flow.

### 3.4 `compile`

If the input did not come from `compose`, throw `compile expects a Pipeline created by compose`.

Traverse breadth-first from the root pipeline, validating each pipeline once by identity. This supports self-reference and mutual recursion via thunks. Evaluate thunks and target factories once upon reaching the branch. Throw immediately on the first violation.

#### Key state

Track `state` (mapping keys to `required` or `optional`, with missing entries meaning unavailable) and `consumed` (keys consumed and yet to be provided again).

Process each edge in this order.

1. Check needs in declaration order. A required key must have `state` exactly equal to `required`. An optional key need only be absent from `consumed` and may be unavailable.
2. Check all consumes in order before changing state. Report “already consumed” for a key in `consumed` and “unavailable” for a key absent from `state` unless needs declares it optional.
3. Apply consumes by removing keys from `state` and adding them to `consumed`.
4. Apply provides by removing keys from `consumed`. For required keys write `required`. For optional keys whose current state is not `required`, write `optional`.

Thus an optional provide preserves an existing required key, while consuming first and then providing optionally downgrades it to optional.

| Violation | Error text |
|---|---|
| required need | `Pipeline "<p>" stage "<s>" requires <dir> key "<k>"<path>, but it is <actual>` |
| Optional need already consumed | `Pipeline "<p>" stage "<s>" needs optional <dir> key "<k>"<path>, but it was consumed and not re-provided` |
| Repeated consumption | `<label> consumes key "<k>", which was already consumed and not re-provided` |
| Consuming an unavailable key | `<label> consumes key "<k>", which is unavailable` |

`<dir>` is `request` or `response`. `<actual>` is `optional` or `unavailable`. The stage label is `Pipeline "<p>" stage "<s>" (<dir><path>)`. On the request path `<path>` is empty. On the response path it starts with a space as shown below.

#### Order within a pipeline

1. Start request state with the pipeline request and apply each step's request edge in order.
2. For a branch tail, perform these checks.
   - Check the branch's own request needs using the branch name as the stage name.
   - Check request consumes for each edge without applying them. Use label `Pipeline "<p>" branch "<b>" (request on edge "<e>")` or `Pipeline "<p>" dynamic branch "<b>" (request)` for a dynamic branch.
   - If shortCircuit is present, validate an upward path with origin `shortCircuit of branch "<b>"` starting at the innermost step.
3. For a terminal tail, check terminal needs, then validate an upward path with origin `terminal "<t>"` starting at the innermost step.
4. Visit steps from outermost to innermost. For each shortCircuit, validate an upward path with origin `shortCircuit of step "<s>"` starting one step outside it. Skip that step's own response edge.

To validate an upward path, initialize state from the origin's response spec and apply step response edges from inside out with `<path>` set to ` on path from <origin>`. At the top check both conditions below.

- Each required response key declared by the pipeline must be required. Otherwise report `Pipeline "<p>" response path from <origin> does not satisfy required response key "<k>" (got <actual>)`.
- Report `Pipeline "<p>" response path from <origin> produces undeclared response key "<k>"` for any undeclared key in state, including optional keys.

#### Connecting tails

For a pipeline tail, proceed as follows.

1. Each required target request key must be required upon reaching the tail. Otherwise report `Pipeline tail "<target>" in pipeline "<p>" requires request key "<k>", but it is <actual>`. Skip optional target keys even if consumed.
2. Enqueue the target on first encounter.
3. Validate the upward path starting from the target response with origin `pipeline tail "<target>"`.

For a branch tail, proceed as follows.

1. Evaluate the factory. If the result is not an object, report `Dynamic branch "<b>" in pipeline "<p>" target factory did not return a targets object`.
2. Resolve each target in key order, invoking thunks here. If the result is not a pipeline, report `Branch target "<key>" on branch "<b>" in pipeline "<p>" did not resolve to a Pipeline`.
3. For a dynamic branch with neither targets nor shortCircuit, report `Dynamic branch "<b>" in pipeline "<p>" has no targets and no shortCircuit declaration`.
4. Process each target in turn.
   - Copy the state at the tail and apply the edge's request consumes and provides with label `Pipeline "<p>" branch "<b>" (request on target "<key>")`.
   - Check required target request keys and report violations as `Branch target "<key>" ("<target>") on branch "<b>" in pipeline "<p>" requires request key "<k>", but it is <actual>`.
   - Enqueue the target on first encounter.
   - Start with the target response and apply the edge's response rules using the branch name as the stage name and `<path>` set to ` on branch target "<key>" ("<target>")`.
   - Preserve consumed state and continue upward with origin `branch target "<key>" of branch "<b>"`.

This gives all edge errors in the current pipeline priority over internal errors in any target pipeline.

The result is an immutable compiled handle whose `name` is the root pipeline name.

## 4. Execution

### 4.1 `run`

`scope.run(compiled, request, services, options?)` proceeds in the following order. Failures in the first four steps throw synchronously at the call site without producing a call.

1. A closed scope raises `Cannot call run on an exited or closed scope`.
2. An invalid compiled handle raises `run() expects a CompiledPipeline created by compile`.
3. In assertion mode the request key set must match the root pipeline request, with context `pipeline "<p>" request`.
4. Resolve the entry point (4.3) and check request Resources (6.4).
5. Create the call and start the first stage.

A run starts with its explicit services argument. A nested `run` uses its own services argument. In Go, `RunWithOptions` accepts `RunCallOptions{Signal: ctx}` after services.

The framework never checks the signal. Even with an already aborted signal, `run`, `next`, and `to` start stages normally and leave the check to the stage.

### 4.2 Call lifecycle

`next`, `to.<key>`, and `run` share this sequence.

1. Create a child node under the caller's cancel node.
2. Register the call as `pending` in the caller's active call set.
3. Synchronously create the child stage scope and transfer request Resources from the caller to that stage.
4. Invoke `execute(req, scope)` synchronously up to its first `await`.
5. Return the call handle.

Go may start step 4 concurrently. Step 3 must finish before return because the caller immediately loses custody of these Resources upon return. Production code in the reference implementation does not rely on the synchronous prefix in step 4.

When the child stage finishes, apply the corresponding rule below.

| Outcome | Handling |
|---|---|
| Success, still active | Transfer response Resources to the call's current owner, set state to `fulfilled`, and deliver the response to waiters |
| Success after cancellation | Discard returned Resources in place, set state to `fulfilled`, and complete the background task. Anyone still awaiting the call receives the response object |
| Failure, still active | Set state to `rejected` and deliver the original error to waiters |
| Failure after cancellation | As above, and also report the error as a `cancelled-call` background error |

State changes and Resource transfers finish before waiters observe the result. The framework preserves error identity without wrapping.

In assertion mode `run` also checks the final result against the root pipeline response with context `pipeline response`. On failure, discard returned Resources and fail the call with the check error.

In the reference implementation a failed call that nobody cancels or awaits triggers Node's `unhandledRejection`. Since `platforms/node` installs no handler for it, the process exits by default. Go has no equivalent mechanism. Stage exit checks and `close` detect these leaks.

### 4.3 Entry resolution and projection

- For `next(req)` the next stage belongs to the same pipeline. Pass the request unchanged, including undeclared keys.
- For `to.<key>(req)` project onto the target pipeline by building a new record in target request spec order with only listed keys actually present.
- If entry lands on a pipeline tail, enter the target pipeline and project onto its request. Repeat until reaching an actual stage. This also causes `run` to project when the entire pipeline consists of a pipeline tail.
- A direct `run` on the root pipeline performs no projection. In production mode extra keys reach the first stage.
- Never project responses.

The caller retains custody of Resources excluded by projection and must handle them or incur a leak error on exit.

### 4.4 `next` and `to`

Both operations accept optional `CallOptions` with `signal` and `services`, including named and dynamic branch targets. Any defined override, even an empty object, requires a `provides` marker. A violation raises `Stage "<name>" cannot override services without declaring services.provides` before launching the call. Shallow-copy the effective services and replace the supplied top-level fields. Descendants inherit that copy. Siblings and the caller retain the original. Dynamic objects accept keys and values without runtime type checks.

Go exposes `NextWithOptions` and `ToWithOptions`. A nil services map inherits the current value. For native service structs, use exported field names and assignable Go values. The copy preserves the concrete type and shares nested objects.

Check that the scope is open, check handoff in assertion mode, resolve the entry point, check Resources, then start execution. The scope check for `to` uses label `to.<key>`, for example `Cannot call to.anthropicMessages on an exited or closed scope`.

In assertion mode the stage's incoming request serves as the handoff baseline with context `stage "<s>" next()` or `stage "<s>" to.<key>()`. Check before projection.

A stage can invoke downstream repeatedly and hold multiple calls concurrently. Its incoming request record remains usable for subsequent calls after the first.

`scope.to` contains all targets in the compiled snapshot. Unregistered keys have no corresponding member, which the stage must handle.

### 4.5 Checks on normal stage return

Immediately mark the scope closed when execute returns, then perform these checks in order.

1. Visit active calls in insertion order.
   - A call from `run` raises `Stage "<s>" exited with an uncancelled scope.run() call`. Even an awaited call requires explicit cancellation or transfer.
   - Any state other than `fulfilled` raises `Stage "<s>" exited with an uncancelled <pending|rejected> child call`.
   - If a continuation already exists, report `Stage "<s>" exited with <n> uncancelled fulfilled continuations`, where `<n>` is the total number of active calls.
2. If there is no continuation, apply the relevant rule.
   - For terminals, assertion mode checks the response with context `terminal "<t>" response`.
   - For a step or branch without a shortCircuit declaration, report `Stage "<s>" returned without a shortCircuit declaration` in all modes.
   - With a declaration, assertion mode checks the response with context `stage "<s>" shortCircuit`.
3. With a continuation, assertion mode checks handoff against that call's response with context `stage "<s>" handoff`.
4. Check and identify the Resources to transfer with the response (6.4).
5. For remaining Resources, `unopened` or `opened` raises `Stage "<s>" exited with unfulfilled resource custody`. Automatically discard `settled` Resources and handle them in the background.
6. Release the continuation by removing it from the active set without aborting its signal. Descendant signals remain connected to the cancellation tree.

Failure at any step or a panic in execute triggers exceptional cleanup (6.6), then fails the call with the original error. Thus a failed check also cancels a completed continuation.

A stage can retain a continuation while returning an object of entirely different shape. Production mode accepts this, while assertion mode rejects it during handoff. The correct approach is to cancel the call first and then return via shortCircuit.

### 4.6 Request memory requirements

The reference implementation drops its request reference before awaiting execute so large payloads can be collected while a stage only waits for downstream or streams data. Stages capture only necessary scalars. Likewise, Go calls, scopes, and Streams must avoid retaining request records long-term except for the assertion-mode baseline copy.

## 5. Cancellation tree and signals

Omitting `signal` inherits the caller's cancellation tree. An explicit signal starts a separate tree with a one-shot listener. An already aborted source takes effect immediately and preserves its reason. Cancelling the caller alone leaves this tree live. Explicitly cancelling the child still aborts its descendants synchronously and leaves the source, caller and siblings alone. The holder remains responsible for the call.

Remove the listener on abort or when a released node has no leases, children or observed signal. A signal acquired before the stage returns continues to receive later cancellation. A resource child holds its lease through normal or exceptional cleanup.

Each call has a node shared by the stage scope and all child scopes it creates. Discarding a Stream therefore leaves its signal intact. Only cancellation of the owning call, exceptional exit, or external abort can abort it.

| Event | Result |
|---|---|
| External signal already aborted at host creation | Root starts aborted with the same reason |
| External signal aborts | The entire connected tree aborts synchronously with the same reason |
| `cancel(call)` | The node's subtree aborts without an explicit reason and receives the default `AbortError` |
| Child created under an aborted node | Child starts aborted and inherits the reason |
| Call completes | Signal state stays unchanged |
| `host.close()` | Cancel remaining active calls individually, remove the external signal listener, and disconnect remaining root children without aborting them |

Each node aborts only once. The first abort determines the reason. Mark the current node and fire its listeners first, then process children depth-first in creation order. By the time `cancel` returns, the aborted state of the entire subtree is visible.

Create `signal` lazily and always return the same instance for a given node. The host scope and its child scopes expose the supplied external signal as `signal`, so `cancel` and `close` leave it unaffected. `signal` remains readable after scope closure.

One special case after closure occurs when a host-level Stream producer draining in the background holds an uncancelled call. `close` leaves this call running and subsequent external aborts no longer reach it. The vectors cover this scenario.

Node reference counting (leases), pruning along the parent chain, and lazy controller creation only reduce memory use and have no other observable effects.

Go implementation notes follow.

- Calling a call's `CancelFunc` at completion would interrupt Streams still transferring data and must be avoided.
- The external reason corresponds to `context.Cause`. The cause of `cancel(call)` must support the default abort.
- `net/http` cancels the request context after the handler returns. The host layer must align this with reference external signal behavior. This module only requires propagation to stop after `close`.

## 6. Resource custody

### 6.1 Resource state machine

The owner is the scope currently holding the Resource. Initially the state is `unopened` and the creating scope owns it.

| Current state | Event | New state | Effect |
|---|---|---|---|
| unopened | Owner calls `open` | opened | Invoke the open hook and return its result |
| unopened | Open hook panics | discarded | Start disposal and throw the original error to the caller |
| unopened | Transfer with request/response or move | unopened | Change only the owner |
| unopened, opened | `control.settle` | settled | Remain with the owner |
| unopened, opened, settled | `control.finish` and child scope checks pass | released | Remove from owner without disposal |
| unopened, opened, settled | `control.finish` with a child scope leak | Unchanged | Throw the leak error with the child scope already closed. The Stream then calls `fail` |
| unopened, opened, settled | `control.fail` | released | Perform exceptional child scope cleanup before removing from owner without disposal |
| unopened, opened, settled | Owner discards | discarded | Remove from owner and start disposal |
| discarded | `finish`, `fail` | discarded | Handle only the child scope |
| settled | Normal owner exit | discarded | Discard automatically |
| unopened, opened | Normal owner exit | discarded | Report a leak and discard during exceptional cleanup |
| released, discarded | Any other operation | Unchanged | Strict operations raise errors and soft operations do nothing |

Once the child scope check in `finish` passes, it never runs again. `settle` has no effect after release or discard. When invoking `control` during setup, the handle does not yet exist. `finish` and `fail` only close the child scope, `settle` has no effect, and the resulting Resource remains `unopened`. Only `unopened` Resources can transfer.

### 6.2 Owner operation errors

| Operation | Condition | Error text |
|---|---|---|
| `open` | Not a Resource | `Invalid Resource handle` |
| `open` | Wrong owner or state other than unopened | `Cannot open Resource: holder does not own unopened custody` |
| `discard` | Not a Resource | `Invalid Resource passed to discard` |
| `discard` | Wrong owner or custody ended | `Cannot discard Resource: holder does not hold active custody` |
| `cancel` | Not an active call of this scope | `Invalid or already-cancelled call passed to cancel` |
| Transfer | Wrong owner | `Cannot transfer Resource: holder does not hold custody` |
| Transfer | Wrong state | `Cannot transfer Resource in "<state>" state: only unopened resources may transfer` |

`scope.discard` is strict and repeated calls raise errors. The opened handle's own `discard` (for example `reader.discard()`) is soft. It does nothing on owner mismatch and permits repeated calls even after scope closure.

### 6.3 dispose

Dispose each Resource at most once. Invoke the dispose hook synchronously.

| Hook outcome | Handling |
|---|---|
| Synchronous return | Clean up the child scope immediately without a background task |
| Returns a thenable | Submit a background task (`resource-dispose`) and clean up the child scope on completion or failure |
| Synchronous panic | Clean up the child scope and report the error as a `resource-dispose` background error. The discard call itself does not throw |

Child scope cleanup means exceptional cleanup per 6.6 unless `finish` or `fail` already closed the scope. Thus disposal of moved-in Resources waits until outer disposal finishes.

### 6.4 Resources across stage boundaries

The handoff value is a request or response record. Discovery examines only top-level values. Count a value that is itself a Resource directly. Otherwise look up its carry declaration and count all Resources listed there. Discovery never traverses nested values.

`carryResources(value, resources)` registers the Resources contained in an object under these rules.

- Return the original object and store the registration by object identity without changing its contents.
- resources accepts a single Resource, an array, null, or undefined. Skip null and undefined array entries.
- Merge repeated declarations, deduplicating by identity in first-occurrence order.
- A non-object value raises `carryResources target must be an object`.
- A non-Resource entry raises `Invalid Resource passed to carryResources` and invalidates the entire new declaration.
- Register nothing if there are no valid entries.

A shallow copy has no registration and requires a fresh declaration. Passing the original object preserves its registration.

Each discovered Resource must belong to the sender and be unopened. Otherwise report the transfer errors in 6.2. Production mode skips discovery and checks when the sender currently holds no Resources. Thus returning an already discarded Resource when the sender holds no others triggers an error only on a subsequent `open`.

Assertion mode also inspects each top-level value recursively.

- An embedded undeclared Resource raises `Undeclared resource discovered inside value at key "<key>"`.
- A declared Resource missing from the value raises `Carried resource not found inside value at key "<key>"`.

### 6.5 Creating Resources and moving custody

`createScopedResource` is internal to the package. The only public entry points are `createStream` and `transformStream`. Follow these steps.

1. An invalid scope raises `Invalid Scope passed to createScopedResource`. A closed scope raises `Cannot call createScopedResource on an exited or closed scope`.
2. Validate `moveResources`.
   - A non-Resource raises `Invalid Resource passed to createScopedResource moveResources`.
   - Wrong ownership, a state other than unopened, or a duplicate raises `Cannot move Resource: holder does not own unopened custody`.
3. Validate `moveCalls`.
   - A duplicate raises `Cannot move call: duplicate call passed to createScopedResource moveCalls`.
   - An inactive call raises `Invalid or already-cancelled call passed to createScopedResource moveCalls`.
   - For a completed call, report `Cannot move call: holder does not own unopened custody of its returned resources` if any Resource it brought in no longer belongs to this scope, is no longer unopened, or also appears among other items to move.
4. Transfer only after all checks pass. Failure leaves custody unchanged.
5. Create a child scope sharing the parent's cancel node, assertion flag, and background submission function. A stage's child scope retains `next`/`to`, `services`, `log`, and `detach` so the producer can initiate new downstream calls after the stage returns.
6. Invoke setup. If it panics, perform exceptional child scope cleanup and throw the original error without creating a Resource.

Moving a pending call changes its owner so future response Resources go directly to the child scope. Moving a fulfilled call also moves the Resources it brought in. The original scope can no longer operate on them and no longer checks them on normal exit.

### 6.6 Scope closure

Perform exceptional cleanup on stage panic, stage exit check failure, `control.fail`, and after disposal.

1. Mark the scope closed.
2. Cancel all active calls in insertion order.
3. Soft-discard all held Resources.
4. Release the cancellation lease.

Cancellation must precede discard. Underlying I/O must see `signal.aborted` before draining begins or the drain may read the entire upstream response.

Normal child scope exit (`control.finish`) follows these steps.

1. Mark the scope closed.
2. Active calls raise `Resource scope exited with <n> uncancelled child call(s)`. Calls from `next` have no continuation privileges here and also require cancellation.
3. Holding unopened or opened Resources raises `Resource scope exited with unfulfilled resource custody`. Automatically discard settled Resources.

After closure all scope operations report `Cannot call <op> on an exited or closed scope`, where `<op>` is `open`, `discard`, `cancel`, `run`, `next`, `to.<key>`, `detach`, or `createScopedResource`.

### 6.7 Call state machine

| State | Event | Result |
|---|---|---|
| pending | Completion | fulfilled, Resources belong to the owner |
| pending | Failure | rejected |
| pending | `cancel` | Remove from the active set, abort the subtree, and submit a `cancelled-call` background task to wait for actual completion |
| pending | move | Child scope becomes owner |
| fulfilled | `cancel` | Remove from the active set, abort the subtree, and soft-discard Resources brought in by this call that still belong to this scope |
| fulfilled | Normal stage return | Release as the continuation with signal unchanged |
| fulfilled | move | Transfer ownership of the call and its Resources to the child scope |
| rejected | `cancel` | Remove from the active set and abort the subtree without a background task |
| Cancelled | `cancel` or move | Error |

Even if this scope has opened a Stream returned by a fulfilled call, `cancel` still discards it and drains it in the background.

## 7. Stream

`Stream<T, E>` is a lazy single-consumer Resource yielding `Result<T, E>`. `Err` represents transport, framing, parsing, premature EOF, or abort failures. Valid protocol error events are `Ok`. A `throw` indicates panic.

### 7.1 Interface

- In `createStream(scope, factory, options)`, `factory(producer)` returns an async sequence and `producer` is the child scope. Copy `moveResources` and `moveCalls` at invocation.
- `scope.open(stream)` returns a reader.
- `reader.next()` returns `{done: false, value: Result}` or `{done: true}`. Deliver yielded item objects unchanged, preserving identity.
- `reader.discard()` performs a soft discard.
- `reader.return()` returns `{done: true}` directly without side effects. Leaving a consumption loop early neither ends the Stream nor releases custody. The consumer must still call `reader.discard()`.

### 7.2 State

Invoke the factory exactly once, on the first `next`.

| Condition | Result of `next()` |
|---|---|
| Discard ended custody | Fail with `Cannot read from StreamReader: custody has ended`. This takes precedence over all other conditions |
| Already panicked | Fail with `Stream has already panicked` and the original error as cause |
| Already at EOF | `{done: true}`, repeatable |
| Producer yields `Ok` | Deliver it |
| Producer yields `Err` | Mark the Resource settled before delivery |
| Producer finishes normally | Invoke `control.finish`. Success yields EOF and a child scope leak counts as a panic |
| Any value yielded after `Err` | Panic with `Stream yielded a value after terminal Err` |
| Yielded item is not a Result | Panic with `Stream must yield Result values created with ok() or err()` |
| Factory or producer panics | Panic and deliver the original error |

On panic, invoke `control.fail` to cancel the producer's calls, discard its Resources, and release this Stream.

EOF and panic automatically release custody. Subsequent `reader.discard()` has no effect and later `next()` still returns EOF or “already panicked”.

After receiving `Err` the consumer may return without discarding. The Resource is settled, so owner exit automatically discards it and drains it in the background.

### 7.3 Concurrent reads

Callers can invoke `next()` while a previous read is pending. Requests execute sequentially in invocation order and each receives its own result. Queued reads receive `Stream has already panicked` after a previous panic or `{done: true}` after EOF. Production code keeps at most one outstanding read but may invoke `discard()` while it is pending.

### 7.4 Disposal and drain

Discard behavior depends on the following conditions.

| Condition | Handling |
|---|---|
| Already at EOF or panicked | Disposal is unreachable |
| Never called `next` (whether opened or not) | Leave the factory unstarted. Invoke `onDisposeUnopened(producer)` with custody intact. After success, cancel remaining moved calls, discard remaining unopened moved Resources, then check normal child scope exit |
| Reading has started | Drain in the background |

The hook can open and consume moved streams. Leaving an opened Resource unsettled raises the Resource scope leak in section 6.6. A thrown error or rejection triggers exceptional cleanup. In Go, `CreateStreamOptions` aliases `StreamOptions`. Its `OnDisposeUnopenedScope` callback receives the producer's `*Scope` and runs as background work. The legacy zero-argument Go callback runs after relinquishing moved custody.

If `onDisposeUnopened` returns a Promise, await it as a background task. Report synchronous and asynchronous failures as `resource-dispose` background errors. An absent hook or synchronous return creates no background task.

Draining follows these rules.

- First wait for outstanding reads to finish and deliver their results to their waiters.
- Then pull and discard items until the producer ends naturally. Never invoke the producer's `return` or forcibly interrupt it.
- Keep pulling after `Err`. The producer must still yield no further values.
- Report producer panic during drain, yield contract violations, and custody leaks as `resource-dispose` background errors. Skip duplicate reporting if a queued read already received the panic.
- Always submit a drain as a single background task.

Producer cleanup therefore has one exit path, running normally to completion. Discarding before cancelling the owning call leaves the producer unaware of abort and drains the entire upstream. If the producer ignores the signal and never finishes, the background task never completes.

### 7.5 `transformStream`

`transformStream(scope, source, transform)` takes custody of `source` immediately. `transform(value, controller)` processes each `Ok` value synchronously.

| Condition | Behavior |
|---|---|
| No emit call | Drop the value |
| `emit` once or more | Yield in order after transform returns. When an emitted value equals the input (`Object.is`), yield the original item object. Otherwise create a new `ok` |
| `fail(error)` | Yield values already emitted during this invocation, then yield `err(error)` and finish |
| `end()` | Yield values already emitted during this invocation, then EOF |
| Upstream `Err` | Forward the original item object without invoking transform and finish |
| Transform panics | Lose values emitted during this invocation and panic the Stream |
| Another invocation after `fail` or `end` | Panic with `Cannot emit after stream transform has ended`, `Cannot fail after stream transform has ended`, or `Cannot end after stream transform has ended` |

On completion, soft discard triggers a background drain of the rest of the source.

## 8. host runtime

### 8.1 State machine

| State | Event | Result |
|---|---|---|
| open | `run`, `open`, `discard`, `cancel`, `createStream` | Run normally |
| open | `close()` | Transition to closed as described below |
| closed | `close()` | Do nothing without error, even if the first call raised an error |
| closed | Other scope operations | Report “exited or closed scope” |
| closed | `drainBackground()`, reading `signal` | Run normally |

`close()` proceeds in this order.

1. Mark closed.
2. Record a leak as `Host closed with <n> uncancelled run(s)` if any uncancelled call remains, completed or otherwise. Otherwise record `Host closed with unfulfilled resource custody` if any unopened or opened Resource remains.
3. Cancel all calls in insertion order.
4. Discard all Resources, including settled ones.
5. Remove the external signal listener.
6. For a leak, throw the error recorded in step 2. Cleanup is already complete.

The normal shutdown order is `cancel(call)`, `reader.discard()`, `close()`.

### 8.2 Background tasks

The three sources are `cancelled-call`, `resource-dispose`, and `detached-worker`. Apply these rules to each task.

1. Invoke `onBackgroundError(error, source)` on failure.
2. Pass the handled promise to `waitUntil`. If `onBackgroundError` returns normally, the promise fulfills. If it throws again, the promise rejects with the new error. Without `onBackgroundError`, ignore the error and fulfill the promise.
3. If `waitUntil` throws synchronously, exclude the task from the pending set and propagate the error to the triggering operation. The state change has already taken effect, leaving the call cancelled or the Resource discarded.

`drainBackground()` waits for the set to empty, including tasks added while waiting, and never fails. It works both before and after `close`.

### 8.3 `detach`

`scope.detach(worker, options?)` schedules the worker asynchronously with the stage's effective services, logger and a separate `DetachedScope`. The worker scope supports only open, discard and cancel. Go exposes `DetachWithOptions(DetachOptions, DetachedWorker)` alongside `Detach(Worker)`.

Validate all `moveCalls` and `moveResources` together as in section 6.5. Register the task with `waitUntil` before transferring custody. Registration failure leaves the holder unchanged and skips the worker. A successful transfer immediately removes the items from the stage. Future responses of pending calls go to the worker. Moving custody preserves each call's cancellation source. Stage exit, cancellation and host closure leave the worker itself running.

On normal return, first check for active calls, then check Resource custody as in section 6.6. The errors are `Detached worker exited with <n> uncancelled child call(s)` and `Detached worker exited with unfulfilled resource custody`. Release settled Resources. On a leak, panic or rejection, close the scope, cancel active calls and discard remaining Resources. Report the error once as `detached-worker`. Background draining includes the worker and its cleanup.

### 8.4 Outer `createHostScope`

The outer layer sets these defaults on the core implementation.

- Enable `assertions` when the environment variable `VITEST` equals `"true"` exactly. Always disable it in production. Go should enable it during `go test` and allow explicit selection because vectors cover both modes.
- `onLog` defaults to `defaultLogSink` and always has a `redactLogSink` wrapper.
- By default `onBackgroundError` sends `{level: "error", stage: "pipeline:host", message: "Background <label> failed", error}` through the above sink. Depending on the source, the label is `cancelled pending call`, `resource background cleanup`, or `detached worker`.

## 9. Assertion mode

In addition to the checks above, assertion mode performs deep freezing.

- Freeze request/response records and all nested objects at handoff. Freeze each item delivered by a Stream except during drain.
- A Resource inside a Stream item triggers a panic with `Undeclared resource discovered inside value`.
- Treat Resources as opaque and skip their internals.
- Cache fully frozen subgraphs free of Resources, cycles, accessors, `Map`, and `Set`. Skip them on subsequent encounters.
- Skip traversal of typed arrays and leave nonempty ones unfrozen. For `Map` and `Set`, traverse elements and freeze the container object. Their contents remain mutable, so exclude them from caching.
- Traverse iteratively without a depth limit, supporting shared subgraphs and cycles.

Go cannot freeze values. Retain contract and Resource declaration checks. Freezing is optional. The reference production mode allows writes to handed-off values without error, but all consumers use copy-on-write and Go code must follow suit.

### 9.1 Exact checks

First require a plain object (prototype `Object.prototype` or null, excluding arrays and class instances), otherwise report `Expected plain object at <context>`. Then check required keys in spec order and report `Missing required key "<k>" at <context>`. Finally check extra keys in object key order and report `Undeclared key "<k>" at <context>`.

### 9.2 Handoff checks

The inputs are the outgoing object out, baseline object in, provides, and consumes. Check in this order.

1. Require out to be a plain object.
2. Every consumed key absent from provides must be absent from out, otherwise report `Consumed key "<k>" must be absent after handoff at <context>`. Check even if in lacks the key.
3. Require every required provide to be present, otherwise report `Required provided key "<k>" missing at <context>`.
4. Retain each unconsumed key from in or report `Non-consumed key "<k>" was dropped across handoff at <context>`, even for optional provides. Keys absent from provides must also retain their values or trigger `Open-set key "<k>" was not preserved across handoff at <context>`.
5. Report extra keys in out as `Undeclared key "<k>" introduced during handoff at <context>`.

## 10. Symbol index

### `core/graph/compile.ts`

| Symbol | Responsibility |
|---|---|
| `presenceLabel` | Display `unavailable` for missing presence and otherwise display presence unchanged |
| `checkConsumes` | Section 3.4 step 2, check only |
| `applyConsumeProvide` | Section 3.4 steps 2–4, updating state in place |
| `applyDirectionStep` | Section 3.4 steps 1–4, processing a complete edge |
| `validateUpwardArm` | Compute one upward path on a copy of the supplied state |
| `validateLocalPipeline` | Validate a single pipeline and return `state` and `consumed` at the tail |
| `compile` | All of 3.4 |

### `core/graph/ir.ts`

| Symbol | Responsibility |
|---|---|
| `EMPTY_SPEC`, `EMPTY_CONSUMES` | Shared empty spec and list |
| `knownSpaces`, `stepInternals`, `branchInternals`, `tailInternals`, `pipelineInternals`, `compiledInternals` | Identity registries mapping handles to internal definitions. Go can use private fields on opaque types |
| `getInternal` | Look up an internal definition by handle. Return undefined for non-objects or unregistered handles |
| `edgeForTarget` | Look up a named branch edge by key or return the shared dynamic branch edge |
| `normalizeStageServices` | Normalize read and override declarations per section 3.1 |
| `validateServiceMarker` | Accept undefined or `SERVICE_MARKER` and reject anything else |
| `normalizeComposeSpec` | Process function reference markers for `compose`, treating undefined as an empty spec |
| `normalizeStageSpec` | Process stage slot markers, treating undefined as an empty spec |
| `normalizeConsumes` | Deduplicate in order, returning an empty list for undefined or empty input |
| `normalizeDirectionEdge` | Normalize needs, provides, and consumes |
| `normalizeBranchOutgoingRequest` | Normalize the request side of an edge and reject needs |
| `normalizeBranchEdge` | Normalize a branch edge |

### `core/graph/space.ts`, `core/graph/stage.ts`

| Symbol | Responsibility |
|---|---|
| `validateSpaces` | Three spaces checks in 3.3 |
| `buildPipelineDescriptor` | Perform all checks in 3.3 and construct PipelineInternal |
| `defineSpace` | Return a new Space token with distinct identity each time |
| `compose` | Validate and return a pipeline handle with `name` |
| `isDynamicTargetMarker` | Determine whether `to` came from `dynamic(edge)` |
| `bindBranchTargets` | 3.2 |
| `defineStep`, `defineTerminal`, `defineBranch` | Section 3.1. The first two return handles with `name`. `defineBranch` returns a handle with `name` and `to` |

### `core/spec.ts`

| Symbol | Responsibility |
|---|---|
| `SLOT_KIND`, `SERVICE_BRAND`, `DYNAMIC_TARGET_BRAND` | Private symbol keys for marker objects |
| `REQUIRED_SLOT`, `OPTIONAL_SLOT`, `SERVICE_MARKER` | Three frozen singleton markers |
| `required`, `optional`, `service` | Return the corresponding singleton. Type arguments have no runtime effect |
| `dynamic` | Wrap an edge declaration as a dynamic target marker without validation |
| `SpaceHandle`, `SpaceHandle.constructor` | Empty frozen objects |
| `StepHandle`, `StepHandle.constructor` | Frozen objects with only `name` |
| `TailHandle`, `TailHandle.constructor` | As above for terminals and bound branches |
| `PipelineHandle`, `PipelineHandle.constructor` | As above |
| `CompiledPipelineHandle`, `CompiledPipelineHandle.constructor` | As above |
| `createSpaceHandle`, `createStepHandle`, `createTailHandle`, `createPipelineHandle`, `createCompiledPipelineHandle` | Construct the handles above |

### `core/log.ts`, `src/log.ts`

| Symbol | Responsibility |
|---|---|
| `noop`, `NOOP_LOGGER` | Logger used without a sink. All four methods are no-ops |
| `createStageLogger` | Return a logger with a fixed `stage` name. `debug`, `info`, and `warn` take `(message, fields?)`, while `error` takes `(message, error?, fields?)`. Omit undefined `fields` and `error` from entries but include a null error. Invoke the sink synchronously and propagate its panic to the caller |
| `REDACTED` (log) | `[REDACTED]` |
| `sanitizeValue` | Replace Secrets with `[REDACTED]`. Recursively copy arrays and plain objects. Return other objects (class instances, Error, Map, etc.) unchanged, relying on embedded Secrets' own rendering protection. Replace repeated objects on the current path with `[Circular]` and expand shared acyclic objects normally |
| `sanitizeFields` | Apply `sanitizeValue` to each field. Return the original object if there are no fields. Exclude `fields` itself from the cycle path so self-references expand one level first |
| `redactLogSink` | Wrap the sink to redact `fields`. Replace `error` itself with `[REDACTED]` only if it is a Secret, otherwise preserve identity without recursion. Leave the original entry unchanged. Output keys in order level, stage, message, fields, error |
| `defaultLogSink` | Invoke console. `error`, `warn`, and `info` use matching methods and other levels use `debug`. Pass message, error (unless undefined), then `{stage, ...fields}`. Within `fields`, `stage` overrides the entry's stage |

Create the stage logger on first access to `scope.log` and reuse it within the scope. Producers log under their stage's name. Host scopes have no logger.

### `core/resource.ts`

| Symbol | Responsibility |
|---|---|
| `ResourceHandle`, `ResourceHandle.constructor` | Frozen empty handles |
| `ResourceHandle.Symbol.toStringTag` | `Resource`, so `Object.prototype.toString` yields `[object Resource]` |
| `resourceInternals`, `carriedResourcesMap` | Identity maps from handles to internal state and objects to carry lists |
| `isResource` | Identify Resources created by this module without throwing on any input |
| `getResourceInternal`, `getCarriedResources` | Query the maps above |
| `carryResources` | 6.4 |
| `releaseCustody` | Transition to released unless already discarded |
| `startDispose` | 6.3 |
| `createResource` | Section 6.5 step 6 and implementation of `control` |
| `discardResource` | Strict and soft semantics in 6.2 |
| `openResource` | 6.1, 6.2 |
| `transferResourceOwnership` | Change owner per 6.2 |

### `core/runtime/custody.ts`

| Symbol | Responsibility |
|---|---|
| `createRootCancelNode`, `createChildCancelNode` | Create nodes per section 5 |
| `abortCancelNode` | Abort depth-first, skipping already aborted nodes |
| `detachRootCancelNode` | Remove the external listener and disconnect children without aborting |
| `pruneCancelNode`, `retainCancelNode`, `releaseCancelNode` | Reference counting and pruning, affecting memory only |
| `getCancelNodeSignal` | Return the external signal for the root. Create and cache signals lazily for other nodes |
| `EMPTY_RESOURCES` (custody) | Shared empty set |
| `createExternalChildCancelNode` | Connect a call to its independent cancellation source |
| `createCustodyState` | Initialize resource and call ownership |
| `createScopeState` | Initialize scope state |
| `getActiveCall`, `addActiveCall`, `deleteActiveCall`, `activeCallCount`, `takeActiveCallEntries` | Maintain active calls in insertion order. The reference implementation avoids a Map for a single call without changing behavior. `takeActiveCallEntries` returns a snapshot without clearing the set |
| `assertScopeOpen` | Closure check in 6.6 |
| `discoverResources` | Top-level discovery in 6.4 |
| `prepareOutbound` | Discovery, checks, and assertion-mode validation in 6.4 without transfer |
| `discardResources` | Soft-discard a group of Resources |
| `launchChildCall` | 4.2 |
| `transferCallOwnership` | Move calls per 6.5 |
| `cancelCallRecord` | Cancel per 6.7. Remove from the set, abort, then discard or submit a background task |
| `releaseContinuation` | Section 4.5 step 6 |
| `hasUnfulfilledResource` | Test for unopened or opened Resources |
| `settleOwnedResourcesOnExit` | Section 4.5 step 5 and section 6.6 normal exit step 3 with error text `<prefix> with unfulfilled resource custody` |
| `cleanupScopeAbnormalExit`, `checkChildNormalExit` | 6.6 |

### `core/runtime/host.ts`, `src/host.ts`

| Symbol | Responsibility |
|---|---|
| `projectPipelineRequest`, `resolvePipelineEntry` | 4.3 |
| `scopeResourceBindings` | Map scope objects to internal state to recognize valid scopes |
| `createScopedResource` | 6.5 |
| `collectMovedCustody`, `applyMovedCustody` | Validate and transfer custody per section 6.5 |
| `cleanupRemainingMovedCustody` | Section 7.4 |
| `makeCustodyOperations` | Open, discard and cancel for a holder |
| `makeScopeOperations` | Public wrappers for `open`, `discard`, `cancel`, and `run` that check closure first |
| `createPlainScope` | Host child scope. Further children are also plain scopes |
| `buildStageScope` | Stage scope and its child scopes with `next`, `to`, `log`, and `detach` |
| `executeStage` | Section 4.2 steps 3–4 and section 4.5. Encountering a pipeline tail after resolution raises `Invariant broken: unresolved pipeline tail "<name>" reached executeStage`, unreachable in normal execution |
| `startCompiledRun` | 4.1 |
| `closeHostState` | 8.1 |
| `createHostScope` | See 8.1 and 8.2 for the core version and 8.4 for the outer version |
| `isVitestEnv` | Read `VITEST` on every host creation |
| `BACKGROUND_ERROR_LABELS` | Three labels in 8.4 |

### `core/runtime/assertions.ts`, `core/runtime/freeze.ts`

| Symbol | Responsibility |
|---|---|
| `freezeValueGraph` | Deep freezer instance treating Resources as opaque with a process-wide cache |
| `freezeValue` | Check Stream items and raise an error upon finding a Resource |
| `freezeAndVerifyOutbound` | Assertion checks and freezing in 6.4 |
| `isPlainObject`, `assertPlainObject`, `assertExactSpec` | 9.1 |
| `assertHandoff` | 9.2 |
| `CLEAN`, `HAS_OPAQUE`, `HAS_CYCLE`, `HAS_DYNAMIC_STATE` | Freeze result flags 0, 1, 2, 4 combined by bitwise OR. Only 0 permits caching |
| `isObj` | Non-null with typeof equal to object |
| `createDeepFreezer` | Freeze traversal in section 9 |

### `src/headers.ts`

All functions leave inputs unchanged. Name comparisons are case-insensitive.

| Symbol | Behavior |
|---|---|
| `assertPlainHeaderValue` | For a Secret value, throw `TypeError` with message `Header "<name>" holds a Secret value and cannot be read as plain text` using the original case of the entry name |
| `getHeader` | Return the first matching value or undefined if absent. Raise an error if the first match is a Secret |
| `getHeaders` | Return all matching values in order. Raise an error if any match is a Secret |
| `headersToPlainEntries` | Convert to a list of `[name, value]` pairs preserving case, order, and duplicates. Raise an error on a Secret |
| `headersFromWebHeaders` | Follow Web `Headers` enumeration order, skipping `set-cookie` and finally appending each `set-cookie` separately |
| `hasHeader` | Test for presence, including Secrets |
| `setHeader` | Write the new name and value at the first match and remove remaining matches. Append if unmatched |
| `deleteHeader` | Remove all matches |
| `filterHeaders` | Keep entries whose predicate returns true. Pass the original name and value (possibly a Secret) to the predicate |

When constructing from `net/http` in Go, reproduce the same order explicitly. Lowercase and sort names, join duplicate values with `, `, and place `set-cookie` last without merging. Reference header values are strings with one code unit per byte. JSON conversion (for example in dumps) interprets non-ASCII values as Latin-1. Go must match this behavior there.

### `src/result.ts`, `src/secret.ts`

| Symbol | Behavior |
|---|---|
| `ok`, `err` | Construct Results without handling Resources |
| `isResult` | Require an object with `ok` exactly true and a `value` key, or `ok` exactly false and an `error` key. Key presence suffices even for undefined values |
| `REDACTED` (secret) | `[REDACTED]` |
| `INSPECT_CUSTOM` | Custom symbol for Node `util.inspect` |
| `SecretHandle`, `SecretHandle.constructor` | Frozen handles with no enumerable properties |
| `SecretHandle.toString`, `SecretHandle.toJSON`, `SecretHandle.Symbol.toPrimitive`, `SecretHandle.INSPECT_CUSTOM` | All return `[REDACTED]` |
| `secretValues` | Map handles to actual values |
| `secret` | Wrap any value in a fresh handle each time, allowing nesting |
| `isSecret` | Identify Secret handles without throwing on any input |
| `unwrapSecret` | Unwrap one layer of a Secret or return other inputs unchanged |

Go's `Secret` must output the same text across all `fmt` verbs, `encoding/json`, and `log/slog`, namely `[REDACTED]`.

### `src/stream.ts`

| Symbol | Behavior |
|---|---|
| `streamHandles` | Identity set of Stream handles |
| `isStream` | Test whether `createStream` or `transformStream` created the value. Streams also satisfy `isResource` |
| `noop`, `EMPTY_RESOURCES` (stream), `EMPTY_CALLS` | Internal constants |
| `createStream` | Sections 7.1–7.4 |
| `transformStream` | 7.5 |

## 11. Vectors

Directory is `internal/pipeline/testdata/vectors/`.

### 11.1 Single-function vectors

Use the format in `docs/spec/README.md` with these additional input markers. `{"$secret": v}` represents `secret(v)`. `{"$error": {...}}` represents an Error. `{"$cycle": {...}}` adds a `self` reference pointing to the decoded object itself. `{"$cycleArray": [...]}` appends the array itself to its end. `{"$instance": {...}}` represents a class instance with the specified fields.

- Specs in `assertExactSpec` and `assertHandoff` use `[[key, presence], ...]`.
- The second argument to `filterHeaders` describes the predicate. `dropLower` drops entries whose lowercase names appear in the list and `keepSecrets` keeps only Secrets.
- Arguments to `headersFromWebHeaders` are key-value pairs appended to `Headers` in order.
- The result of `secret` summarizes the different renderings.
- The result of `defaultLogSink` lists console methods invoked and their arguments.
- `createHostScope` records default logging for all three background failures.

### 11.2 `graph-scenarios.json`

Each entry declares `graph` and uses the pipeline specified by `compile` as input to `compile`. A null `compile` requests construction only. The outcome is either `result` (`name` and `resolvedTargets` in traversal order) or `error` (`phase` is `define`, `bind`, `compose`, or `compile`, and `ref` identifies the location).

`graph` contains four maps, `steps`, `terminals`, `branches`, and `pipelines`, built in that order and in file key order within each map. Map keys are IDs. When `name` is omitted, the name defaults to the ID.

- All specs use `[[key, "required" | "optional" | "bad"], ...]`. `bad` denotes an invalid marker.
- `services: "bad"` denotes an invalid services marker.
- Branch `to` is `[[edge, declaration], ...]` or `{"$dynamic": declaration}`.
- Pipeline `stages` references use `step:<id>`, `terminal:<id>`, `branch:<id>` (unbound), `pipeline:<id>`, or `{"branch": id, "to": targets}`. Unrecognized strings denote invalid entries.
- Targets use `[[key, target], ...]` or `{"$factory": same list or null}`. A target is a pipeline ID, `terminal:<id>`, `{"$thunk": id}`, or `{"$invalid": ...}`.
- `spaces` lists Space numbers and defaults to one Space. Strings represent invalid Spaces.

Go may skip vectors for invalid inputs excluded by its type system (invalid markers, Spaces, or entries) unless plugin entry points require dynamic validation.

### 11.3 `runtime-scenarios.json`, `custody-scenarios.json`, `stream-scenarios.json`

Each entry is a small program requiring a corresponding test interpreter. The table lists top-level fields.

| Field | Meaning |
|---|---|
| `graph` | As in 11.2 with an additional `program` for stages |
| `host` | Host program operating on the host scope |
| `preAborted` | Abort the external signal with the given reason before creating the host |
| `waitUntilThrows` | On invocation n of `waitUntil`, throw `waitUntil-closed` and exclude that invocation from the result |
| `onBackgroundErrorRethrows` | `onBackgroundError` rethrows after recording |
| `laneKeys` | Rename the specified stage's lane to `<id>@<req[key]>` |
| `concurrentReads` | Multiple reads are outstanding. The interpreter must register `pull` in program order |
| `expect`, `expectAssertions` | Production results, with separate assertion-mode results where different |
| `before` | `[a, b]` requires event a to precede b |
| `abortedBefore` | a is an `onAbort` label indicating that the signal must already be aborted when b is recorded. The callback need not have run |

Compile all pipelines before starting. After the host program ends, wait for all background tasks to finish before comparing results.

`expect` contains the following fields.

- `lanes` lists events for each execution body. Order must match within each lane. There is no ordering requirement across lanes. Lane names are `host`, `<stage>#<execution number>`, `stream:<name>`, `unopened:<name>`, `open:<name>`, `setup:<name>`, `dispose:<name>`, `transform:<name>`, `detach:<lane>#<sequence number>`, and `abort:<lane>`.
- `background` lists what `onBackgroundError` received, compared as a multiset.
- `waitUntil` lists each task's final state, compared as a multiset.
- `logs` lists entries received by the core sink.
- `hostError` is the error thrown by the host program.

In results, `{"$resource": name}` denotes a Resource and `{"$error": {...}}` denotes an error. Ignore key order in comparisons. Map the default abort error to `AbortError` and `This operation was aborted`.

Expressions include `{"$": "a/b/c"}` for variable and field access, `$ok`, `$err`, `$secret`, `$undefined`, `$carry: [value, resources]`, `$merge: [object...]` for merging in order into a new object, `$omit: [object, key list]`, `$error: text` (identical text denotes the same error within a scenario), `$signal: "aborted" | "reason"`, `$has`, `$is` (identity equality), `$isStream`, and `$isResource`. Predefined variables are `req` and `services`. Inner execution bodies can read outer variables.

Operations follow.

| Operation | Meaning |
|---|---|
| `log tag [expr]` | Record `[tag, value]` |
| `let v expr`, `throw expr`, `return expr`, `break`, `yield expr` | Language constructs |
| `next v req`, `to v edge req`, `run v pipeline req [services]` | Start a call without waiting. Pass an invalid value when pipeline is `$invalid` |
| `await v call` | Await and store the result in v (discard if null) |
| `settle call` | Await and record `settled:<call>` or `rejected:<call>` |
| `cancel call`, `discard res`, `open v res` | Scope operations. Pass an invalid value when call is `$invalid` |
| `read reader [v]` | Read once and record |
| `pull v reader` | Start a read without waiting and later use `settle` |
| `each reader v ops` | Iterate. `break` does not discard |
| `readerDiscard h`, `readerReturn r` | The handle's own discard and `return()` |
| `stream v options` | Invoke `createStream` with a `producer` program and additional `moveResources`, `moveCalls`, `onDisposeUnopened`, and `factoryThrow` options. Record `factory` when the factory runs |
| `transform v source rules` | Invoke `transformStream`, taking the first rule whose `when` matches or that lacks `when`, and execute `do` |
| `resource v options` | Internal `createScopedResource` with `setup` and `dispose` programs plus `openThrow`. Default disposal records `dispose` synchronously |
| `control res op` | Invoke the Resource's `finish`, `fail`, or `settle` |
| `detach ops`, `stageLog level args...`, `onAbort tag` | Corresponding capabilities |
| `gate g`, `release g` | Wait for or open a named gate. The name can be an expression |
| `abort [reason]`, `close`, `drain` | External abort, `host.close()`, `host.drainBackground()` |
| `throws op` | Execute op and record `threw` with the error or `noThrow` |
| `try ops v catchOps finallyOps` | Propagate errors when catchOps is null |
| `if cond ops elseOps` | Conditional |

Hooks use `{"sync": ops}` for synchronous return or `{"async": ops}` for a Promise return.

The number of `waitUntil` entries is observable. Synchronous disposal contributes none, while each drain and each pending cancellation contributes one.
