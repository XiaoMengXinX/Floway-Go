// Package composition connects a source and a target protocol to a translation.
//
// A protocol package implements [SourceProtocol] to serve clients of its
// protocol and [TargetProtocol] to use upstreams of it; [Compose] combines one
// of each. The package also has what most targets need to write a request:
// [AssignCallIDs], [AllocateToolNames], [EnvelopeRootToolSchemas] and
// [SegmentTurns], to be applied in this order.
package composition
