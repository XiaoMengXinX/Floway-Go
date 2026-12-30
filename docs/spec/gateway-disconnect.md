# Client disconnects in the gateway

## Attempt lifetime

The selected candidate's resolved `model.options.onClientDisconnect` controls each attempt. Only `complete` enables retention. The default `cancel` follows the normal pipeline cancellation tree. A cancelled scope entering the retention stage returns an aborted operation immediately.

For `complete`, the gateway supplies an independent signal and an attempt controller to the target's metering and dispatch stages. Failover, translation, collection and tool loops keep the foreground signal. Subrequests share the client signal and HTTP capture, with their own dump reference and retention notification. The upstream arms the controller just before sending. Scope cancellation retains the attempt only if it is armed and the client signal has also ended. Other cancellations reach the upstream directly.

Retention marks the dump with `clientDisconnected: true` and takes custody of the outbound socket, if any. The foreground receives an aborted result with its cancellation reason. A detached worker takes a pending call, waits for its result and consumes any successful stream. A stream already handed to the foreground delivers a terminal abort and resumes the outstanding read during disposal. Disposal before the first pull opens and drains the inner stream only for a retained attempt. Draining stops at EOF or the first failed item. It never replays an event to the foreground.

The controller cancels the attempt after 600,000 ms of retention with `Client disconnect drain timeout`. Completion disposes the controller and closes the retained socket once. Background success selects the upstream in the dump. Protocol failures identify the upstream. Transport failures select the upstream before recording the failure. Producer errors also record a failure. An abort alone adds no failure.

## Settlement

Metering runs on the target protocol, including translated requests. Chat streams use their latest valid usage. A normal EOF without usage records one request. Token-count operations record scalar performance. Gemini image output selects generation or editing according to inline image input and suppresses first-token timing. Compact Responses also suppresses first-token timing.

Text completions use the last usage-only chunk and most recent service tier. Audio transcriptions use the last done event, with request-only settlement on ordinary completion or non-aborted, non-panicking failure without a measurement. Image streams charge once for the last completed event. Decision, embeddings and rerank extract scalar usage. Alpha Search passthrough wraps dispatch directly, including calls from subrequests.

A stream settles once, before emitting a terminal failure. EOF takes precedence over a simultaneous cancellation. Aborts and panics suppress performance samples. In-band errors still reach the usage accumulator and make an otherwise normal EOF a failed performance sample. If the foreground has already disconnected when the event arrives, metering records `Upstream SSE reported an error`. All background writes belong to the host drain. Compact summary and replay collection return aborted operations with the original reason and preserve translation metadata.

## Host completion

Before HTTP headers, disconnect returns 499 with an empty body. A retained exchange archives 499 with empty headers, zero bytes and no raw response capture. Other pre-header disconnects discard the staged dump. Once SSE begins, the archive keeps the sent status and complete serialized frames, including a frame whose write failed partway through. The host cancels the call, discards the reader and closes the host. It waits for background work before archiving or discarding, then releases offloaded fields.

Each Responses WebSocket turn has its own host. Connection shutdown cancels the turn before closing the connection's outbound slot. A retained socket leaves that slot synchronously, so later generations can run while the previous one drains. A hard interrupt sends acceptance before cancelling the turn with `WebSocket turn interrupted`. Pending items are interrupted in output-index order and completed items form the interrupted snapshot and incomplete response. Successful delivery records 200. A retained downstream stop without a source failure records 499. Other delivery failures record 500 and failed turns evict the previous snapshot.

Turn archives wait only for their own background work. Retired packs wait for all turns that could still reference them. Connection cleanup waits for all turn finalizers.
