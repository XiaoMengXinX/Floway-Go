package core

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var (
	TestUint16BE     = uint16be
	TestResponseID   = upstreamResponseID
	TestFrameHead    = errorFrameHead
	TestWireLines    = wireLines
	TestFirstHeaders = firstTurnHeaders
)

func ParseFrameForTest(text string) (*jsonx.Object, string, error) {
	object, problem := parseJSONObjectFrame(text)
	if problem != nil {
		return nil, problem.message, problem.cause
	}
	return object, "", nil
}

func OpInfoForTest(op ProtocolOp) (bool, bool, bool) {
	spec := protocolOps[op]
	return spec.stream != nil, spec.scalar != nil, spec.error != nil
}

func UseVectorBoundary(t *testing.T) {
	old := readRandom
	t.Cleanup(func() { readRandom = old })
	readRandom = func(p []byte) (int, error) {
		for i := range p {
			p[i] = byte(i * 17)
		}
		return len(p), nil
	}
}

var TestHeaders = headersFromLines

func FlightKeyForTest(g *OAuthFlightRegistry) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key := range g.flights {
		return key
	}
	return ""
}

var (
	TestClaudeCodeIdentityBlock        = claudeCodeIdentityBlock
	TestClaudeCodeDefaultTemplateBlock = claudeCodeDefaultTemplateBlock
	TestClaudeCodeLeanTemplateBlock    = claudeCodeLeanTemplateBlock
	TestAttachDef                      = attachAnthropicBetaHeaderStageDef
	TestReadDef                        = readHTTPResponseStageDef
	TestSendDef                        = sendHTTPStageDef
	TestBuildDef                       = buildHTTPDef
	TestFilterDef                      = filterDef
	TestWSDef                          = sendWSDef
	TestSessionDef                     = sessionDef
	TestDecodeDef                      = decodeProtocolDef
	TestResponsesDef                   = decodeResponsesDef
)

var BeginCaptureForTest = beginCapture
var (
	WireForTest       = func(c *capturedRequest) bodysource.Replayable { return c.body }
	RespondForTest    = (*capturedRequest).responseStarted
	AbortForTest      = (*capturedRequest).abort
	FailForTest       = (*capturedRequest).fail
	FailSourceForTest = (*capturedRequest).failBodySource
	CompleteForTest   = (*capturedRequest).completeWithoutUpload
)
