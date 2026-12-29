package pipeline

import (
	"encoding/json"
	"io"
	"math"
	"math/big"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// console writes to one stream like the methods of the JavaScript console.
type console struct {
	out    io.Writer
	colors func() bool
}

var (
	stdout = console{os.Stdout, func() bool { return colorize(os.Stdout) }}
	stderr = console{os.Stderr, func() bool { return colorize(os.Stderr) }}
)

func (c *console) log(args ...any) {
	line := jsonx.ToWellFormed(formatConsole(c.colors(), args...)) + "\n"
	// A log line that cannot be written has nowhere to be reported.
	_, _ = io.WriteString(c.out, line)
}

// formatConsole is Node's util.formatWithOptions: placeholders in a leading
// string take the arguments after it, and the rest is separated by spaces.
func formatConsole(colors bool, args ...any) string {
	var text strings.Builder
	separator := ""
	if format, ok := args[0].(string); ok && len(args) > 1 {
		used, substituted := substitute(&text, format, args[1:], colors)
		if !substituted {
			text.WriteString(format)
		}
		args = args[1+used:]
		separator = " "
	}
	for _, arg := range args {
		text.WriteString(separator)
		separator = " "
		if literal, ok := examine(arg).value.(jsText); ok {
			text.WriteString(string(literal))
		} else {
			text.WriteString(inspect(arg, 2, colors))
		}
	}
	return text.String()
}

// substitute writes format with its placeholders replaced and returns how many
// arguments they took. It writes nothing if there are none.
func substitute(text *strings.Builder, format string, args []any, colors bool) (used int, substituted bool) {
	last := 0
	for i := 0; i < len(format)-1; i++ {
		if format[i] != '%' {
			continue
		}
		i++
		if format[i] == '%' {
			text.WriteString(format[last:i])
			last = i + 1
			continue
		}
		if used == len(args) {
			continue
		}
		value, ok := placeholder(format[i], args[used], colors)
		if !ok {
			continue
		}
		used++
		text.WriteString(format[last : i-1])
		text.WriteString(value)
		last = i + 1
	}
	if last > 0 {
		text.WriteString(format[last:])
	}
	return used, last > 0
}

func placeholder(verb byte, arg any, colors bool) (value string, ok bool) {
	number := func(f float64) (string, bool) { return formatNumber(f), true }
	switch verb {
	case 's':
		node := examine(arg)
		if literal, ok := node.value.(jsText); ok {
			return string(literal), true
		}
		if node.class == "Uint8Array" {
			return arrayText(node, nil), true
		}
		return inspect(arg, 0, false), true
	case 'd', 'i', 'f':
		if thrown, ok := arg.(*Thrown); ok {
			arg = thrownValue(thrown)
		}
		if i, ok := arg.(*big.Int); ok && i != nil {
			if verb == 'f' {
				f, _ := i.Float64()
				return number(f)
			}
			return i.String() + "n", true
		}
		switch verb {
		case 'd':
			return number(toNumber(arg))
		case 'i':
			return number(parseInteger(arg))
		}
		return number(parseFloat(arg))
	case 'j':
		return stringify(arg), true
	case 'O':
		return inspect(arg, 2, colors), true
	case 'o':
		return (&inspector{depth: 4, colors: colors, showHidden: true}).value(arg, 0), true
	case 'c':
		return "", true
	}
	return "", false
}

// toNumber is JavaScript's Number(value).
func toNumber(value any) float64 {
	if date, ok := value.(time.Time); ok {
		return float64(date.UnixMilli())
	}
	switch value := scalar(value).(type) {
	case nil:
		return 0
	case bool:
		if value {
			return 1
		}
		return 0
	case float64:
		return value
	case string:
		text := jsonx.Trim(value)
		switch {
		case text == "":
			return 0
		case numericLiteral.MatchString(text):
			f, _ := strconv.ParseFloat(text, 64)
			return f
		case radixLiteral.MatchString(text):
			i, _ := new(big.Int).SetString(text, 0)
			f, _ := new(big.Float).SetInt(i).Float64()
			return f
		}
	}
	return math.NaN()
}

var (
	numericLiteral = regexp.MustCompile(`^[+-]?(Infinity|(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?)$`)
	radixLiteral   = regexp.MustCompile(`^0([xX][0-9a-fA-F]+|[oO][0-7]+|[bB][01]+)$`)
	floatPrefix    = regexp.MustCompile(`^[+-]?(Infinity|(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?)`)
	integerPrefix  = regexp.MustCompile(`^[+-]?(0[xX][0-9a-fA-F]*|\d+)`)
)

// parseFloat is JavaScript's Number.parseFloat(value).
func parseFloat(value any) float64 {
	match := floatPrefix.FindString(jsonx.Trim(scalarText(value)))
	if match == "" {
		return math.NaN()
	}
	f, _ := strconv.ParseFloat(match, 64)
	return f
}

// parseInteger is JavaScript's Number.parseInt(value).
func parseInteger(value any) float64 {
	match := integerPrefix.FindString(jsonx.Trim(scalarText(value)))
	if match == "" {
		return math.NaN()
	}
	base := 10
	if digits := strings.TrimLeft(match, "+-"); len(digits) > 1 && (digits[1] == 'x' || digits[1] == 'X') {
		base = 0
	}
	i, ok := new(big.Int).SetString(match, base)
	if !ok {
		return math.NaN()
	}
	f, _ := new(big.Float).SetInt(i).Float64()
	if f == 0 && match[0] == '-' {
		return math.Copysign(0, -1)
	}
	return f
}

// scalarText is JavaScript's String(value) as far as it can start with a number.
func scalarText(value any) string {
	switch value := scalar(value).(type) {
	case float64:
		return jsonx.FormatFloat(value)
	case string:
		return value
	}
	return ""
}

// stringify is JSON.stringify for the arguments of a log call.
func stringify(value any) string {
	plain, ok := jsonValue(value, nil)
	if !ok {
		return "[Circular]"
	}
	if plain == jsonx.Undefined {
		return "undefined"
	}
	encoded, err := jsonx.Encode(plain)
	if err != nil {
		return inspect(value, 0, false)
	}
	return string(encoded)
}

// jsonValue converts value to the JSON value model. ok is false for a cycle.
func jsonValue(value any, path []visited) (plain any, ok bool) {
	node := examine(value)
	switch v := node.value.(type) {
	case *big.Int:
		panic(&TypeError{"Do not know how to serialize a BigInt"})
	case jsText:
		return string(v), true
	case json.RawMessage:
		f, _ := strconv.ParseFloat(string(v), 64)
		return jsonx.Float(f), true
	}
	switch {
	case node.primitive:
		return node.value, true
	case node.class == "Function":
		return jsonx.Undefined, true
	case node.class == "Date", node.class == "": // has a toJSON method
		return node.text("\n"), true
	}
	if node.identified {
		if slices.Contains(path, node.id) {
			return nil, false
		}
		path = append(slices.Clip(path), node.id)
	}
	if node.class == "Uint8Array" {
		object := jsonx.NewObject()
		for i, b := range node.items {
			object.Set(strconv.Itoa(i), jsonx.Int(int64(b.(byte))))
		}
		return object, true
	}
	if node.array {
		items := make([]any, len(node.items))
		for i, item := range node.items {
			if items[i], ok = jsonValue(item, path); !ok {
				return nil, false
			}
		}
		return jsonx.NewArray(items...), true
	}
	object := jsonx.NewObject()
	for _, member := range node.members {
		if member.hidden {
			continue
		}
		plain, ok := jsonValue(member.value, path)
		if !ok {
			return nil, false
		}
		object.Set(member.name, plain)
	}
	return object, true
}

// colorize decides like Node whether output to file is colored.
func colorize(file *os.File) bool {
	if force, ok := os.LookupEnv("FORCE_COLOR"); ok {
		return slices.Contains([]string{"", "1", "true", "2", "3"}, force)
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0 && terminalHasColors(os.LookupEnv, runtime.GOOS)
}

func terminalHasColors(lookup func(string) (string, bool), system string) bool {
	env := func(name string) string { value, _ := lookup(name); return value }
	has := func(name string) bool { _, ok := lookup(name); return ok }
	term := env("TERM")
	switch {
	case env("NODE_DISABLE_COLORS") != "" || env("NO_COLOR") != "" || term == "dumb":
		return false
	case system == "windows" || env("TMUX") != "" || has("TF_BUILD") && has("AGENT_NAME"):
		return true
	case has("CI"):
		return slices.ContainsFunc(coloringCI, has) || env("CI_NAME") == "codeship"
	case has("TEAMCITY_VERSION"):
		return coloringTeamCity.MatchString(env("TEAMCITY_VERSION"))
	case slices.Contains([]string{"iTerm.app", "HyperTerm", "MacTerm", "Apple_Terminal"}, env("TERM_PROGRAM")):
		return true
	}
	return env("COLORTERM") != "" || coloringTerm.MatchString(strings.ToLower(term))
}

var (
	coloringCI = []string{"APPVEYOR", "BUILDKITE", "CIRCLECI", "DRONE", "GITEA_ACTIONS",
		"GITHUB_ACTIONS", "GITLAB_CI", "TRAVIS"}
	coloringTeamCity = regexp.MustCompile(`^(9\.(0*[1-9]\d*)\.|\d{2,}\.)`)
	coloringTerm     = regexp.MustCompile(`^(eterm|cons25|console|cygwin|dtterm|gnome|hurd|jfbterm|konsole|kterm|mlterm|mosh|putty|st|terminator)$|` +
		`ansi|color|linux|direct|^con[0-9]*x[0-9]|^rxvt|^screen|^xterm|^vt100|^vt220`)
)
