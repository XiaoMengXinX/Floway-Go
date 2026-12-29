package claudecode

import p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"

var TestAddOAuthBeta = addOAuthBeta
var TestSteps = map[string]p.StepDef{
	"claudeCodeLoadAccountStage":                       loadAccountDef,
	"claudeCodeAuthenticateRequestStage":               authenticateDef,
	"claudeCodeAnthropicMessagesBuildHttpRequestStage": buildRequestDef,
	"claudeCodeObserveTerminalSentinelStage":           observeSentinelDef,
	"claudeCodeCaptureQuotaStage":                      captureQuotaDef,
}

func CaptureLogs(record func(string, ...any)) func() {
	old := logLine
	logLine = func(level, line string) { record(level, line) }
	return func() { logLine = old }
}
