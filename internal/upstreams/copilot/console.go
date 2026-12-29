package copilot

import (
	"fmt"
	"os"
)

func consoleWarn(args ...any) { fmt.Fprintln(os.Stderr, args...) }
