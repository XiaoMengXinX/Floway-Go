package ollama

import (
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

var TestSteps = map[string]p.StepDef{
	"ollamaArmProbesStage": armProbesDef,
}
