package pipeline

import (
	"reflect"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/logcapture"
)

// LogLevel is the severity of a [LogEntry].
type LogLevel string

const (
	LevelDebug LogLevel = "debug"
	LevelInfo  LogLevel = "info"
	LevelWarn  LogLevel = "warn"
	LevelError LogLevel = "error"
)

// Fields are the structured details of a log entry in the order in which they
// print. Values are scalars, nested Fields, slices and the types of this package
// and of package jsonx; maps print with sorted keys.
type Fields []Field

// F returns a log field.
func F(name string, value any) Field { return Field{name, value} }

// Get returns the value of a field. ok distinguishes a nil value from a missing
// field.
func (fs Fields) Get(name string) (value any, ok bool) {
	for _, field := range fs {
		if field.Name == name {
			return field.Value, true
		}
	}
	return nil, false
}

func (fs Fields) unique() Fields {
	return objectLiteral(fs, func(f Field) string { return f.Name })
}

func (r Record) logFields() Fields {
	fields := make(Fields, len(r.fields))
	for i, f := range r.fields {
		fields[i] = *f
	}
	return fields
}

// LogEntry is one message of a stage. Fields and Error are nil if not given.
type LogEntry struct {
	Level    LogLevel
	Stage    string
	Message  string
	Error    error
	Fields   Fields
	redacted bool
}

func logError(err error) error {
	if thrown, ok := err.(*Thrown); ok && thrown != nil && thrown.Value == jsonx.Undefined {
		return nil
	}
	return err
}

// Members lists the present properties in JavaScript enumeration order.
func (e LogEntry) Members() Fields {
	e.Error = logError(e.Error)
	fields := Fields{F("level", string(e.Level)), F("stage", e.Stage), F("message", e.Message)}
	if e.Error != nil && !e.redacted {
		fields = append(fields, F("error", e.Error))
	}
	if e.Fields != nil {
		fields = append(fields, F("fields", e.Fields))
	}
	if e.Error != nil && e.redacted {
		fields = append(fields, F("error", e.Error))
	}
	return fields
}

// LogSink receives log entries, possibly from several goroutines at once.
type LogSink func(LogEntry)

// Logger writes entries under the name of one stage. A repeated field replaces
// the earlier one.
type Logger struct {
	stage string
	sink  LogSink
}

var silentLogger = &Logger{}

// NewLogger returns a Logger for stage. Without a sink it does nothing.
func NewLogger(stage string, sink LogSink) *Logger {
	if sink == nil {
		return silentLogger
	}
	return &Logger{stage, sink}
}

func (l *Logger) Debug(message string, fields ...Field) { l.log(LevelDebug, message, nil, fields) }
func (l *Logger) Info(message string, fields ...Field)  { l.log(LevelInfo, message, nil, fields) }
func (l *Logger) Warn(message string, fields ...Field)  { l.log(LevelWarn, message, nil, fields) }

// Error logs a failure; err may be nil.
func (l *Logger) Error(message string, err error, fields ...Field) {
	l.log(LevelError, message, err, fields)
}

func (l *Logger) log(level LogLevel, message string, err error, fields Fields) {
	if l.sink == nil {
		return
	}
	if fields != nil {
		fields = fields.unique()
	}
	l.sink(LogEntry{Level: level, Stage: l.stage, Message: message, Fields: fields, Error: logError(err)})
}

// RedactLogSink wraps sink so that no entry reaches it with a Secret in its
// fields or as its error. Lists, maps, records, headers, results and JSON values
// are copied with "[REDACTED]" in place of each Secret, whatever the depth.
// Structs and errors are passed on as they are and rely on how Secret renders
// itself.
func RedactLogSink(sink LogSink) LogSink {
	return func(entry LogEntry) {
		if entry.Fields != nil {
			entry.Fields = sanitizeFields(entry.Fields, nil)
		}
		entry.Error = logError(entry.Error)
		if IsSecret(thrownValue(entry.Error)) {
			entry.Error = sanitizeValue(entry.Error, nil).(error)
		}
		entry.redacted = true
		sink(entry)
	}
}

// thrownValue returns what a plugin or a stage threw: the value inside err if it
// only serves to carry one, and err itself otherwise.
func thrownValue(err error) any {
	var seen []error
	for {
		if nilPointer(err) {
			return nil
		}
		var value any
		switch failure := err.(type) {
		case *Thrown:
			value = failure.Value
		case *PanicError:
			value = failure.Value
		default:
			return err
		}
		cause, ok := value.(error)
		if !ok {
			return value
		}
		if slices.Contains(seen, err) {
			return "[Circular]"
		}
		seen = append(seen, err)
		err = cause
	}
}

func sanitizeFields(fields Fields, path []visited) Fields {
	clean := make(Fields, 0, len(fields))
	for _, field := range fields {
		if field.Name != "__proto__" {
			clean = append(clean, Field{field.Name, sanitizeValue(field.Value, path)})
		}
	}
	return clean
}

// sanitizeValue copies value with Secrets replaced. path holds the containers
// being copied, to recognize one that contains itself.
func sanitizeValue(value any, path []visited) any {
	if value == nil || nilPointer(value) {
		return nil
	}
	switch v := value.(type) {
	case anySecret:
		if IsSecret(v) {
			return redacted
		}
	case jsonx.Number:
		if v.IsRaw() {
			return jsonx.NewObject(jsonx.M("rawJSON", v.String()))
		}
		return v
	case Header:
		if v.IsSecret() {
			return Plain(v.Name, redacted)
		}
		return v
	}
	if !maySanitize(reflect.TypeOf(value)) {
		return value
	}
	if id, ok := identityOf(value); ok {
		if slices.Contains(path, id) {
			return "[Circular]"
		}
		path = append(slices.Clip(path), id)
	}
	switch v := value.(type) {
	case *Thrown:
		return &Thrown{sanitizeValue(v.Value, path)}
	case *PanicError:
		return &PanicError{sanitizeValue(v.Value, path), v.Stack}
	case anyResult:
		result := v.untyped()
		if result.Err != nil {
			clean := sanitizeValue(result.Err, path)
			if failure, ok := clean.(error); ok {
				return Result[any]{Err: failure}
			}
			return Result[any]{Err: &Thrown{clean}}
		}
		return Result[any]{Value: sanitizeValue(result.Value, path)}
	case Fields:
		return sanitizeFields(v, path)
	case Record:
		return NewRecord(sanitizeFields(v.logFields(), path)...)
	case Headers:
		clean := make(Headers, len(v))
		for i, header := range v {
			clean[i] = sanitizeValue(header, path).(Header)
		}
		return clean
	case *jsonx.Object:
		clean := jsonx.NewObject()
		for name, member := range v.All() {
			if name != "__proto__" {
				clean.Define(name, sanitizeValue(member, path))
			}
		}
		return clean
	case *jsonx.Array:
		clean := make([]any, 0, v.Len())
		for _, item := range v.All() {
			clean = append(clean, sanitizeValue(item, path))
		}
		return jsonx.NewArray(clean...)
	}
	switch v := reflect.ValueOf(value); v.Kind() {
	case reflect.Map:
		clean := reflect.MakeMapWithSize(reflect.MapOf(v.Type().Key(), reflect.TypeFor[any]()), v.Len())
		for entries := v.MapRange(); entries.Next(); {
			if entries.Key().Kind() == reflect.String && entries.Key().String() == "__proto__" {
				continue
			}
			item := reflect.New(clean.Type().Elem()).Elem()
			if sanitized := sanitizeValue(entries.Value().Interface(), path); sanitized != nil {
				item.Set(reflect.ValueOf(sanitized))
			}
			clean.SetMapIndex(entries.Key(), item)
		}
		return clean.Interface()
	default:
		clean := make([]any, v.Len())
		for i := range clean {
			clean[i] = sanitizeValue(v.Index(i).Interface(), path)
		}
		return clean
	}
}

// maySanitize reports whether t needs traversal. Nested containers may form
// cycles, even when their element types are concrete.
func maySanitize(t reflect.Type) bool {
	switch t {
	case reflect.TypeFor[Record](), reflect.TypeFor[*jsonx.Object](), reflect.TypeFor[*jsonx.Array](),
		reflect.TypeFor[*Thrown](), reflect.TypeFor[*PanicError]():
		return true
	}
	if isResultType(t) {
		return true
	}
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Map, reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Map && t.Key().Kind() == reflect.String {
			return true
		}
		item := t.Elem()
		switch item.Kind() {
		case reflect.Map, reflect.Slice, reflect.Array:
			return true
		}
		return item == reflect.TypeFor[jsonx.Number]() || item == reflect.TypeFor[Header]() || item == reflect.TypeFor[Field]() ||
			item.Implements(reflect.TypeFor[anySecret]()) || maySanitize(item)
	}
	return false
}

// identityOf tells containers apart. ok is false for a value without identity,
// such as an array, which cannot contain itself.
func identityOf(value any) (id visited, ok bool) {
	if record, isRecord := value.(Record); isRecord {
		value = record.fields
	}
	switch v := reflect.ValueOf(value); v.Kind() {
	case reflect.Slice:
		return visited{v.Pointer(), v.Len(), v.Type()}, v.Len() > 0
	case reflect.Map, reflect.Pointer:
		return visited{v.Pointer(), 0, v.Type()}, true
	}
	return visited{}, false
}

// DefaultLogSink prints entries like the JavaScript console: the message, the
// error if there is one, and an object of the stage and the fields. Warnings and
// errors go to standard error and everything else to standard output. A field
// called "stage" takes the place of the entry's stage.
func DefaultLogSink(entry LogEntry) {
	args := consoleArguments(entry)
	if logcapture.Record(string(entry.Level), args...) {
		return
	}
	if entry.Level == LevelWarn || entry.Level == LevelError {
		stderr.log(args...)
	} else {
		stdout.log(args...)
	}
}

func consoleArguments(entry LogEntry) []any {
	args := []any{entry.Message}
	if err := logError(entry.Error); err != nil {
		args = append(args, err)
	}
	return append(args, append(Fields{F("stage", entry.Stage)}, entry.Fields...).unique())
}
