// Package coretest runs the scenario vectors of upstream pipelines, which are
// described in docs/spec/upstreams-core-scenarios.md. It is imported by tests
// only.
//
// A vendor lists its scenario files next to its other vectors:
//
//	func TestVectors(t *testing.T) {
//		scenario := coretest.Scenario(coretest.Options{Pipelines: vendor.Pipelines})
//		testvec.RunWith(t, testvec.Options{Markers: coretest.Markers}, testvec.Handlers{
//			"scenario-openaiResponses": scenario,
//			"scenario-authentication":  scenario,
//		})
//	}
//
// Every scenario runs in a bubble of package synctest. There, time.Now returns
// the time that the scenario prescribes, sleeping takes no time, and goroutines
// left behind fail the test.
//
// Expected texts can contain placeholders such as <uuid:1>, <uuidv7:1> and
// <random:1>. They stand for a value of their format, and repeated ones in a
// scenario for the same value.
package coretest
