package claudecode

import (
	"fmt"
	"os"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

var logLine = func(level, line string) {
	out := os.Stdout
	if level == "warn" {
		out = os.Stderr
	}
	fmt.Fprintln(out, j.ToWellFormed(line))
}

func needsQuoting(r rune) bool { return r == '"' || r == '=' || j.IsSpace(r) }
func formatValue(v any) string {
	if v == nil || v == j.Undefined {
		return "null"
	}
	if str, ok := v.(string); ok && (str == "" || strings.IndexFunc(str, needsQuoting) >= 0) {
		return j.Quote(str)
	}
	return common.StringOf(v)
}

func formatLogLine(event string, fields *j.Object) string {
	var line strings.Builder
	line.WriteString(event)
	for key, v := range fields.All() {
		line.WriteByte(' ')
		line.WriteString(key)
		line.WriteByte('=')
		line.WriteString(formatValue(v))
	}
	return line.String()
}

func LogInfo(event string, fields *j.Object) { logLine("info", formatLogLine(event, fields)) }
func LogWarn(event string, fields *j.Object) { logLine("warn", formatLogLine(event, fields)) }
