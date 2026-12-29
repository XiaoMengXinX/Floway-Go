package pipeline

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// The defaults of util.inspect.
const (
	inspectLineLength   = 80
	inspectCompact      = 3
	inspectMaxItems     = 100
	inspectMaxText      = 10000
	inspectMinSplitText = 16
)

// inspect renders value like Node's util.inspect with default options, down to
// the given depth.
func inspect(value any, depth int, colors bool) string {
	return (&inspector{depth: depth, colors: colors}).value(value, 0)
}

// jsText is the text of a JavaScript string, as opposed to a rendering that
// needs no quotes.
type jsText string

type arrayBuffer struct{ length int }

// anatomy is what inspection distinguishes about a value.
type anatomy struct {
	// A primitive has nothing but a value: nil, bool, jsText, json.RawMessage for
	// a number, jsonx.Number for raw JSON, *big.Int or jsonx.Undefined.
	primitive bool
	value     any

	class      string // of the constructor
	prefix     string // before the bracket, with a space
	array      bool
	items      []any    // of an array
	pairs      [][2]any // of a Map
	members    []member
	id         visited
	identified bool

	// text renders the value itself, before its members. It gets the prefix for
	// further lines. style applies if there are no members.
	text  func(newline string) string
	style string
}

type member struct {
	name   string
	value  any
	hidden bool // not enumerable, printed in brackets
}

func primitive(value any) anatomy { return anatomy{primitive: true, value: value} }

func plainObject(fields Fields) anatomy {
	node := anatomy{class: "Object"}
	for _, field := range fields {
		node.members = append(node.members, member{name: field.Name, value: field.Value})
	}
	return node
}

func numberOf(text string) anatomy { return primitive(json.RawMessage(text)) }

func namedHandle(class, name string) anatomy {
	node := plainObject(Fields{F("name", name)})
	node.class, node.prefix = class, class+" "
	return node
}

// examine maps a Go value to the JavaScript value it stands for.
func examine(value any) anatomy {
	node := examineContent(value)
	if !node.primitive {
		node.id, node.identified = identityOf(value)
	}
	return node
}

func examineContent(value any) anatomy {
	if nilPointer(value) {
		return primitive(nil)
	}
	switch v := value.(type) {
	case nil, bool, *big.Int:
		return primitive(v)
	case string:
		return primitive(jsText(v))
	case anySecret:
		if IsSecret(v) {
			return rendered(redacted)
		}
	case jsonx.Number:
		if v.IsRaw() {
			return primitive(v)
		}
		return numberOf(formatNumber(v.Float64()))
	case jsonx.LazyText:
		structure, _ := jsonx.Encode(v)
		parsed, _ := jsonx.Parse(string(structure))
		return examineContent(parsed)
	case time.Time:
		return anatomy{class: "Date", style: "date", text: func(string) string {
			return v.UTC().Format("2006-01-02T15:04:05.000Z")
		}}
	case error:
		return examineError(v)
	case Header:
		return anatomy{class: "Array", array: true, items: []any{v.Name, v.shown()}}
	case LogEntry:
		return plainObject(v.Members())
	case Record:
		return plainObject(v.logFields())
	case Fields:
		return plainObject(v.unique())
	case anyResult:
		if !isResultType(reflect.TypeOf(v)) {
			return examineGo(v)
		}
		if result := v.untyped(); result.Err != nil {
			return plainObject(Fields{F("ok", false), F("error", result.Err)})
		} else {
			return plainObject(Fields{F("ok", true), F("value", result.Value)})
		}
	case *Compiled:
		if v.root != nil {
			return namedHandle("CompiledPipelineHandle", v.Name())
		}
	case *Pipeline:
		return namedHandle("PipelineHandle", v.Name())
	case *Step:
		return namedHandle("StepHandle", v.Name())
	case *Terminal:
		return namedHandle("TailHandle", v.Name())
	case *BoundBranch:
		if v.Branch != nil {
			return namedHandle("TailHandle", v.Name())
		}
	case Resource:
		return anatomy{class: "ResourceHandle [Resource]", prefix: "ResourceHandle [Resource] "}
	case *jsonx.Object:
		var fields Fields
		for name, member := range v.All() {
			fields = append(fields, F(name, member))
		}
		return plainObject(fields)
	case *jsonx.Array:
		return anatomy{class: "Array", array: true, items: v.Items()}
	case arrayBuffer:
		return anatomy{class: "ArrayBuffer", prefix: "ArrayBuffer ", members: []member{{name: "byteLength", value: v.length, hidden: true}}}
	case []byte:
		node := anatomy{class: "Uint8Array", prefix: fmt.Sprintf("Uint8Array(%d) ", len(v)), array: true}
		for _, b := range v {
			node.items = append(node.items, b)
		}
		return node
	}
	if value == jsonx.Undefined {
		return primitive(value)
	}
	return examineGo(value)
}

// rendered is an object that decides itself how it looks.
func rendered(text string) anatomy {
	return anatomy{text: func(newline string) string { return strings.ReplaceAll(text, "\n", newline) }}
}

// examineGo covers the types that have no fixed counterpart.
func examineGo(value any) anatomy {
	v := reflect.ValueOf(value)
	if text, ok := value.(fmt.Stringer); ok {
		return primitive(jsText(text.String()))
	}
	switch v.Kind() {
	case reflect.Bool:
		return primitive(v.Bool())
	case reflect.String:
		return primitive(jsText(v.String()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return numberOf(strconv.FormatInt(v.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return numberOf(strconv.FormatUint(v.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		return numberOf(formatNumber(v.Float()))
	case reflect.Pointer:
		return examineContent(v.Elem().Interface())
	case reflect.Slice, reflect.Array:
		node := anatomy{class: "Array", array: true}
		for i := range v.Len() {
			node.items = append(node.items, v.Index(i).Interface())
		}
		return node
	case reflect.Map:
		return examineMap(v)
	case reflect.Struct:
		var fields Fields
		for _, field := range reflect.VisibleFields(v.Type()) {
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if len(field.Index) > 1 {
				parent := v.Type().Field(field.Index[0])
				if tag, _, _ := strings.Cut(parent.Tag.Get("json"), ","); tag != "" {
					continue
				}
			}
			if field.IsExported() && (!field.Anonymous || name != "") && name != "-" {
				if inner, err := v.FieldByIndexErr(field.Index); err == nil {
					fields = append(fields, F(cmp.Or(name, field.Name), inner.Interface()))
				}
			}
		}
		return plainObject(fields.unique())
	case reflect.Func:
		return anatomy{class: "Function", style: "special", value: v.Type().NumIn(), text: func(string) string { return "[Function (anonymous)]" }}
	}
	return primitive(jsText(fmt.Sprint(value)))
}

// examineMap gives an object if the keys are strings, and a Map otherwise.
func examineMap(v reflect.Value) anatomy {
	if v.Type().Key().Kind() == reflect.String {
		items := map[string]any{}
		for entries := v.MapRange(); entries.Next(); {
			items[entries.Key().String()] = entries.Value().Interface()
		}
		var fields Fields
		for _, name := range slices.Sorted(maps.Keys(items)) {
			fields = append(fields, F(name, items[name]))
		}
		return plainObject(fields.unique())
	}
	node := anatomy{class: "Map", prefix: fmt.Sprintf("Map(%d) ", v.Len())}
	for entries := v.MapRange(); entries.Next(); {
		node.pairs = append(node.pairs, [2]any{entries.Key().Interface(), entries.Value().Interface()})
	}
	slices.SortFunc(node.pairs, func(a, b [2]any) int {
		x, y := reflect.ValueOf(a[0]), reflect.ValueOf(b[0])
		if x.CanInt() && y.CanInt() {
			return cmp.Compare(x.Int(), y.Int())
		}
		return cmp.Compare(fmt.Sprint(a[0]), fmt.Sprint(b[0]))
	})
	return node
}

func examineError(err error) anatomy {
	stack := ""
	switch failure := err.(type) {
	case *Thrown:
		return examineContent(thrownValue(failure))
	case *PanicError:
		thrown := thrownValue(failure)
		if _, plugin := failure.Value.(*Thrown); plugin || IsSecret(thrown) {
			return examineContent(thrown)
		}
		stack = stackFrames(failure.Stack)
		if cause, ok := thrown.(error); ok {
			err = cause
		} else {
			err = &PanicError{Value: thrown}
		}
	}
	name := errorName(err)
	node := anatomy{class: name}
	if name == "AbortError" || name == "TimeoutError" {
		node.class = "DOMException"
		name = "DOMException [" + name + "]"
	}
	if message := err.Error(); message != "" {
		name += ": " + message
	}
	node.text = func(newline string) string {
		if stack == "" {
			return "[" + strings.ReplaceAll(name, "\n", newline) + "]"
		}
		return strings.ReplaceAll(name+"\n"+stack, "\n", newline)
	}
	if _, isPanic := err.(*PanicError); !isPanic {
		if cause := errors.Unwrap(err); cause != nil {
			node.members = []member{{name: "cause", value: cause, hidden: true}}
		}
	}
	return node
}

// errorName returns the JavaScript class that err stands for.
func errorName(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName()
	}
	return "Error"
}

// stackFrames converts a Go stack trace to the notation of JavaScript, starting
// with the function that panicked.
func stackFrames(trace []byte) string {
	lines := strings.Split(strings.TrimSpace(string(trace)), "\n")
	var frames []string
	for i := 1; i+1 < len(lines); i += 2 {
		function, location := lines[i], strings.TrimSpace(lines[i+1])
		if strings.HasPrefix(function, "panic(") {
			frames = nil // so far, the handling of the panic
			continue
		}
		if at := strings.LastIndexByte(function, '('); at > 0 && !strings.HasPrefix(function, "created by ") {
			function = function[:at]
		}
		location, _, _ = strings.Cut(location, " +0x")
		frames = append(frames, "    at "+function+" ("+location+")")
	}
	return strings.Join(frames, "\n")
}

func checkPrimitiveConversion(node anatomy) {
	if jsonx.IsRawNumber(node.value) || node.class == "Object" && slices.ContainsFunc(node.members, func(m member) bool { return m.name == "toString" }) {
		panic(&TypeError{"Cannot convert object to primitive value"})
	}
}

// scalar applies the primitive conversions used by numeric placeholders.
func scalar(value any) any {
	node := examine(value)
	checkPrimitiveConversion(node)
	if node.array {
		return arrayText(node, nil)
	}
	if !node.primitive {
		return jsonx.Undefined
	}
	switch v := node.value.(type) {
	case nil, bool:
		return v
	case jsText:
		return string(v)
	case json.RawMessage:
		f, _ := strconv.ParseFloat(string(v), 64)
		return f
	}
	return jsonx.Undefined
}

// Array toString joins elements with commas, leaving cyclic references,
// null and undefined empty.
func arrayText(node anatomy, path []visited) string {
	if node.identified {
		if slices.Contains(path, node.id) {
			return ""
		}
		path = append(path, node.id)
	}
	var text strings.Builder
	for i, item := range node.items {
		if i != 0 {
			text.WriteByte(',')
		}
		element := examine(item)
		checkPrimitiveConversion(element)
		switch {
		case element.array:
			text.WriteString(arrayText(element, path))
		case !element.primitive:
			text.WriteString("[object Object]")
		case element.value != nil && element.value != jsonx.Undefined:
			if number, ok := element.value.(json.RawMessage); ok {
				f, _ := strconv.ParseFloat(string(number), 64)
				text.WriteString(jsonx.FormatFloat(f))
			} else {
				text.WriteString(fmt.Sprint(element.value))
			}
		}
	}
	return text.String()
}

func formatNumber(f float64) string {
	if f == 0 && math.Signbit(f) {
		return "-0"
	}
	return jsonx.FormatFloat(f)
}

// inspector follows the structure of util.inspect, as its line breaks depend on
// details of the traversal.
type inspector struct {
	depth      int
	colors     bool
	showHidden bool

	indent   int
	seen     []visited
	circular map[visited]int
	// innermost is the depth of the object visited last.
	innermost int
}

func (c *inspector) newline() string { return "\n" + strings.Repeat(" ", c.indent) }

func (c *inspector) value(value any, depth int) string {
	node := examine(value)
	if node.primitive {
		return c.primitive(node.value)
	}
	if node.identified && slices.Contains(c.seen, node.id) {
		if c.circular == nil {
			c.circular = make(map[visited]int)
		}
		if c.circular[node.id] == 0 {
			c.circular[node.id] = len(c.circular) + 1
		}
		return c.style(fmt.Sprintf("[Circular *%d]", c.circular[node.id]), "special")
	}

	if c.showHidden {
		switch node.class {
		case "Function":
			node.members = []member{{"length", node.value, true}, {"name", "", true}}
		case "Array":
			node.members = append(node.members, member{name: "length", value: len(node.items), hidden: true})
		case "Uint8Array":
			n := len(node.items)
			node.members = []member{
				{"BYTES_PER_ELEMENT", 1, true}, {"length", n, true},
				{"byteLength", n, true}, {"byteOffset", 0, true},
				{"buffer", arrayBuffer{n}, true},
			}
		}
	}
	opening, closing := node.prefix+"{", "}"
	if node.array {
		opening, closing = node.prefix+"[", "]"
	}
	base := ""
	if node.text != nil {
		base = node.text(c.newline())
	}
	if len(node.items)+len(node.pairs)+len(node.members) == 0 {
		if node.text != nil {
			return c.style(base, node.style)
		}
		return opening + closing
	}
	if depth > c.depth {
		return c.style("["+node.class+"]", "special")
	}
	depth++
	c.innermost = depth
	c.seen = append(c.seen, node.id)
	output := c.content(node, depth)
	c.seen = c.seen[:len(c.seen)-1]
	if index := c.circular[node.id]; node.identified && index > 0 {
		base = strings.TrimSuffix(c.style(fmt.Sprintf("<ref *%d>", index), "special")+" "+base, " ")
	}
	return c.join(node, output, base, opening, closing, depth)
}

// content renders what goes between the brackets.
func (c *inspector) content(node anatomy, depth int) []string {
	var output []string
	c.indent += 2
	defer func() { c.indent -= 2 }()
	for _, item := range node.items[:min(len(node.items), inspectMaxItems)] {
		output = append(output, c.value(item, depth))
	}
	for _, pair := range node.pairs[:min(len(node.pairs), inspectMaxItems)] {
		output = append(output, c.value(pair[0], depth)+" => "+c.value(pair[1], depth))
	}
	if more := len(node.items) + len(node.pairs) - inspectMaxItems; more > 0 {
		output = append(output, "... "+plural(more, "more item"))
	}
	for _, member := range node.members {
		name := ""
		switch {
		case member.name == "__proto__":
			name = "['__proto__']"
		case identifier.MatchString(member.name):
			name = member.name
		default:
			name = c.style(quote(member.name), "string")
		}
		if member.hidden {
			name = "[" + name + "]"
		}
		output = append(output, name+": "+c.value(member.value, depth))
	}
	return output
}

var identifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*$`)

func plural(n int, noun string) string {
	if n > 1 {
		noun += "s"
	}
	return strconv.Itoa(n) + " " + noun
}

// join puts the entries on one line if they are short and not nested deeply.
func (c *inspector) join(node anatomy, output []string, base, opening, closing string, depth int) string {
	entries := len(output)
	if node.array && entries > 6 {
		output = c.group(output, node.items)
	}
	if base != "" {
		opening = base + " " + opening
	}
	if c.innermost-depth < inspectCompact && entries == len(output) && !strings.Contains(base, "\n") {
		// The 1 is for the space that base does not have in this calculation.
		start := len(output) + c.indent + jsonx.UTF16Len(opening) + 10
		if base != "" {
			start--
		}
		if c.fits(output, start) {
			return opening + " " + strings.Join(output, ", ") + " " + closing
		}
	}
	newline := c.newline()
	return opening + newline + "  " + strings.Join(output, ","+newline+"  ") + newline + closing
}

func (c *inspector) fits(output []string, start int) bool {
	length := len(output) + start
	if length+len(output) > inspectLineLength {
		return false
	}
	for _, entry := range output {
		if strings.Contains(entry, "\n") {
			return false
		}
		if length += jsonx.UTF16Len(c.uncolored(entry)); length > inspectLineLength {
			return false
		}
	}
	return true
}

// group arranges many short array elements in columns.
func (c *inspector) group(output []string, items []any) []string {
	const separator = 2
	count := min(len(output), inspectMaxItems) // without "... more items"
	total, longest := 0, 0
	widths := make([]int, count)
	for i := range widths {
		widths[i] = displayWidth(c.uncolored(output[i]))
		total += widths[i] + separator
		longest = max(longest, widths[i])
	}
	column := longest + separator
	if column*3+c.indent >= inspectLineLength ||
		float64(total)/float64(column) <= 5 && longest > 6 {
		return output
	}
	bias := math.Sqrt(float64(column) - float64(total)/float64(len(output)))
	biased := math.Max(float64(column)-3-bias, 1)
	columns := min(
		int(math.Floor(math.Sqrt(2.5*biased*float64(count))/biased+0.5)),
		(inspectLineLength-c.indent)/column,
		inspectCompact*4,
		15,
	)
	if columns <= 1 {
		return output
	}
	columnWidths := make([]int, columns)
	for i, width := range widths {
		columnWidths[i%columns] = max(columnWidths[i%columns], width+separator)
	}
	alignRight := !slices.ContainsFunc(items[:min(len(items), len(output))], func(item any) bool {
		switch examine(item).value.(type) {
		case json.RawMessage, *big.Int:
			return false
		}
		return true
	})
	var lines []string
	for row := 0; row < count; row += columns {
		var line strings.Builder
		end := min(row+columns, count)
		for i := row; i < end; i++ {
			text, width := output[i], columnWidths[i-row]-widths[i]
			if i < end-1 {
				text += ", "
			}
			padding := strings.Repeat(" ", max(width-separator, 0))
			switch {
			case alignRight:
				line.WriteString(padding + text)
			case i < end-1:
				line.WriteString(text + padding)
			default:
				line.WriteString(text)
			}
		}
		lines = append(lines, line.String())
	}
	return append(lines, output[count:]...)
}

func (c *inspector) primitive(value any) string {
	switch value := value.(type) {
	case nil:
		return c.style("null", "null")
	case bool:
		return c.style(strconv.FormatBool(value), "boolean")
	case jsonx.Number:
		return c.style(value.String(), "number")
	case json.RawMessage:
		return c.style(string(value), "number")
	case *big.Int:
		return c.style(value.String()+"n", "bigint")
	case jsText:
		return c.text(string(value))
	}
	return c.style("undefined", "undefined")
}

// text quotes a string, one line of it at a time if it is long.
func (c *inspector) text(text string) string {
	trailer := ""
	length := jsonx.UTF16Len(text)
	if length > inspectMaxText {
		trailer = "... " + plural(length-inspectMaxText, "more character")
		text, length = jsonx.Slice(text, 0, inspectMaxText), inspectMaxText
	}
	if length <= inspectMinSplitText || length <= inspectLineLength-c.indent-4 {
		return c.style(quote(text), "string") + trailer
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		lines[i] = c.style(quote(line), "string")
	}
	return strings.Join(lines, " +"+c.newline()+"  ") + trailer
}

// quote writes a string literal with the quotes that need the fewest escapes.
func quote(text string) string {
	mark := byte('\'')
	if strings.Contains(text, "'") {
		if !strings.Contains(text, `"`) {
			mark = '"'
		} else if !strings.Contains(text, "`") && !strings.Contains(text, "${") {
			mark = '`'
		}
	}
	quoted := make([]byte, 0, len(text)+2)
	quoted = append(quoted, mark)
	for i := 0; i < len(text); i++ {
		b := text[i]
		switch {
		case b == '\\' || b == '\'' && mark == '\'':
			quoted = append(quoted, '\\', b)
		case b < 0x20 || b == 0x7f:
			quoted = append(quoted, escapeControl(b)...)
		case b == 0xc2 && i+1 < len(text) && text[i+1] < 0xa0:
			i++
			quoted = append(quoted, escapeControl(text[i])...)
		case b == 0xed && i+2 < len(text) && text[i+1] >= 0xa0: // a lone surrogate
			quoted = fmt.Appendf(quoted, `\u%x`, 0xd000|int(text[i+1]&0x3f)<<6|int(text[i+2]&0x3f))
			i += 2
		default:
			quoted = append(quoted, b)
		}
	}
	return string(append(quoted, mark))
}

func escapeControl(b byte) string {
	switch b {
	case '\b':
		return `\b`
	case '\t':
		return `\t`
	case '\n':
		return `\n`
	case '\f':
		return `\f`
	case '\r':
		return `\r`
	}
	return fmt.Sprintf(`\x%02X`, b)
}

// inspectStyles holds the codes that start and end a color.
var inspectStyles = map[string][2]string{
	"special":   {"36", "39"},
	"number":    {"33", "39"},
	"bigint":    {"33", "39"},
	"boolean":   {"33", "39"},
	"undefined": {"90", "39"},
	"null":      {"1", "22"},
	"string":    {"32", "39"},
	"date":      {"35", "39"},
}

func (c *inspector) style(text, name string) string {
	style, ok := inspectStyles[name]
	if !c.colors || !ok {
		return text
	}
	return "\x1b[" + style[0] + "m" + text + "\x1b[" + style[1] + "m"
}

var colorCode = regexp.MustCompile(`\x1b\[\d*m`)

func (c *inspector) uncolored(text string) string {
	if !c.colors {
		return text
	}
	return colorCode.ReplaceAllString(text, "")
}

// displayWidth returns the number of terminal columns that text takes.
func displayWidth(text string) int {
	width := 0
	for _, r := range text {
		switch {
		case r < 0x7f:
			if r >= 0x20 {
				width++
			}
		case r != 0xad && unicode.In(r, unicode.Mn, unicode.Me, unicode.Cc, unicode.Cf) || r >= 0x1160 && r <= 0x11a7:
		case unicode.Is(wideCharacters, r):
			width += 2
		default:
			width++
		}
	}
	return width
}
