package jsonx_test

import (
	"cmp"
	"errors"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func encode(t *testing.T, v jsonx.Value) string {
	t.Helper()
	data, err := jsonx.Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestObjectOrder(t *testing.T) {
	o := jsonx.NewObject(jsonx.M("b", nil), jsonx.M("10", true), jsonx.M("9", true), jsonx.M("a", nil), jsonx.M("gone", jsonx.Undefined))
	o.Set("b", "kept")
	o.Delete("a")
	o.Set("0", "")
	o.Set("a", "last")
	o.Set("9", jsonx.Undefined)
	if got, want := encode(t, o), `{"0":"","10":true,"b":"kept","a":"last"}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestInsertionOrderedObject(t *testing.T) {
	t.Parallel()
	o := jsonx.NewInsertionOrderedObject()
	o.Set("z", true)
	o.Set("10", nil)
	o.Set("2", false)
	o.Set("10", "updated")
	var seen []string
	for key := range o.All() {
		seen = append(seen, key)
		if key == "z" {
			o.Delete("10")
			o.Set("10", "reinserted")
			o.Set("0", nil)
		}
	}
	if !slices.Equal(seen, []string{"z", "10", "2"}) {
		t.Fatalf("iteration visited %q", seen)
	}
	const want = `{"z":true,"2":false,"10":"reinserted","0":null}`
	if got := encode(t, o); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	var chunks strings.Builder
	for chunk, err := range jsonx.EncodeChunks(o) {
		if err != nil {
			t.Fatal(err)
		}
		chunks.Write(chunk)
	}
	if chunks.String() != want {
		t.Errorf("chunks encoded %s", chunks.String())
	}
	ordinary := jsonx.NewObject()
	ordinary.Assign(o)
	parsed, err := jsonx.Parse(want)
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range []*jsonx.Object{ordinary, parsed.(*jsonx.Object)} {
		if got := obj.Keys(); !slices.Equal(got, []string{"0", "2", "10", "z"}) {
			t.Errorf("ordinary object keys %q", got)
		}
	}
}

func TestInsertionOrderOnCopy(t *testing.T) {
	t.Parallel()
	o := jsonx.NewInsertionOrderedObject()
	o.Set("first", nil)
	for i := 24; i > 0; i-- {
		o.Set(strconv.Itoa(i), jsonx.Int(int64(i)))
	}
	for _, copied := range []*jsonx.Object{o.ShallowCopy(), jsonx.Clone(o).(*jsonx.Object)} {
		copied.Set("23", jsonx.Undefined)
		copied.Set("24", "updated")
		copied.Set("0", "new")
		keys := copied.Keys()
		if !slices.Equal(keys[:3], []string{"first", "24", "22"}) || keys[len(keys)-1] != "0" {
			t.Errorf("copied keys %q", keys)
		}
		if copied.Has("23") || copied.Field("24") != "updated" || copied.Field("22") != jsonx.Int(22) {
			t.Error("lookup differs after deletion and update")
		}
	}
	if o.Has("0") || !o.Has("23") || o.Field("24") != jsonx.Int(24) {
		t.Error("copy changed original")
	}
}

func TestObjectMissingAndNull(t *testing.T) {
	o := jsonx.NewObject(jsonx.M("null", nil))
	if v, ok := o.Get("null"); v != nil || !ok {
		t.Errorf("null member: %v, %v", v, ok)
	}
	if v, ok := o.Get("missing"); v != nil || ok {
		t.Errorf("missing member: %v, %v", v, ok)
	}
	if o.Field("null") != nil || o.Field("missing") != jsonx.Undefined {
		t.Error("Field does not distinguish null from missing")
	}
	parent, _ := o.Object("missing")
	if _, ok := parent.String("deeper"); ok || parent.Len() != 0 {
		t.Error("nil object is not empty")
	}
}

// TestObjectLarge checks the indexed representation against a plain model.
func TestObjectLarge(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	o := jsonx.NewObject()
	model := map[string]float64{}
	var names []string // non-index keys by insertion
	for i := range 5000 {
		key := strconv.Itoa(random.IntN(60))
		if random.IntN(2) == 0 {
			key = "k" + key
		}
		_, exists := model[key]
		if random.IntN(3) == 0 {
			if o.Delete(key) != exists {
				t.Fatalf("Delete(%s) disagrees", key)
			}
			delete(model, key)
			names = slices.DeleteFunc(names, func(name string) bool { return name == key })
			continue
		}
		o.Set(key, jsonx.Int(int64(i)))
		model[key] = float64(i)
		if !exists && key[0] == 'k' {
			names = append(names, key)
		}
	}
	var want []string
	for key := range model {
		if key[0] != 'k' {
			want = append(want, key)
		}
	}
	slices.SortFunc(want, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
	want = append(want, names...)
	if got := o.Keys(); !slices.Equal(got, want) {
		t.Fatalf("keys %q\nwant %q", got, want)
	}
	for key, value := range model {
		if n, ok := o.Number(key); !ok || n.Float64() != value {
			t.Errorf("%s: got %v, want %v", key, n, value)
		}
	}
	parsed, err := jsonx.Parse(encode(t, o))
	if err != nil || !jsonx.Equal(parsed, o) || !slices.Equal(parsed.(*jsonx.Object).Keys(), want) {
		t.Errorf("round trip differs: %v", err)
	}
}

func TestObjectModifiedWhileIterating(t *testing.T) {
	o := jsonx.NewObject(jsonx.M("a", nil), jsonx.M("b", nil), jsonx.M("c", nil))
	var seen []string
	for key := range o.All() {
		seen = append(seen, key)
		o.Delete(key)
		o.Set("1", nil)
		o.Set(key+"'", nil)
	}
	if want := []string{"a", "b", "c"}; !slices.Equal(seen, want) {
		t.Errorf("visited %q, want %q", seen, want)
	}
	if want := []string{"1", "a'", "b'", "c'"}; !slices.Equal(o.Keys(), want) {
		t.Errorf("left %q, want %q", o.Keys(), want)
	}
}

func TestCloneIsIndependent(t *testing.T) {
	inner := jsonx.NewArray(jsonx.NewObject(jsonx.M("x", jsonx.Int(1))))
	original := jsonx.NewObject(jsonx.M("a", inner), jsonx.M("b", inner))
	before := encode(t, original)
	clone := jsonx.Clone(original).(*jsonx.Object)
	if !jsonx.Equal(clone, original) {
		t.Fatal("clone differs")
	}
	a, _ := clone.Array("a")
	a.At(0).(*jsonx.Object).Set("x", "changed")
	if b, _ := clone.Array("b"); encode(t, b) != encode(t, inner) || encode(t, original) != before {
		t.Error("clone shares structure")
	}
}

// TestUTF16Helpers compares the string helpers with their definition on slices
// of code units.
func TestUTF16Helpers(t *testing.T) {
	alphabet := []uint16{'a', 'b', 0xE9, 0x4E2D, 0xD83D, 0xDE00, 0xD800, 0xDC00, 0xFFFD}
	random := rand.New(rand.NewPCG(3, 4))
	text := func(limit int) []uint16 {
		units := make([]uint16, random.IntN(limit))
		for i := range units {
			units[i] = alphabet[random.IntN(len(alphabet))]
		}
		return units
	}
	bound := func(index, length int) int {
		if index < 0 {
			index += length
		}
		return min(max(index, 0), length)
	}
	for range 50000 {
		units, other := text(10), text(4)
		s, o := jsonx.FromUTF16(units), jsonx.FromUTF16(other)
		if !slices.Equal(jsonx.UTF16Units(s), units) || jsonx.UTF16Len(s) != len(units) {
			t.Fatalf("%x: units or length", units)
		}
		if got := jsonx.UTF16Units(jsonx.Concat(s, "", o)); !slices.Equal(got, slices.Concat(units, other)) {
			t.Fatalf("Concat(%x, %x) = %x", units, other, got)
		}
		start, end := random.IntN(24)-12, random.IntN(24)-12
		from, to := bound(start, len(units)), bound(end, len(units))
		if got := jsonx.UTF16Units(jsonx.Slice(s, start, end)); !slices.Equal(got, units[from:max(from, to)]) {
			t.Fatalf("Slice(%x, %d, %d) = %x", units, start, end, got)
		}
		if got, want := jsonx.Compare(s, o), slices.Compare(units, other); got != want {
			t.Fatalf("Compare(%x, %x) = %d", units, other, got)
		}
		searchFrom, want := random.IntN(12), -1
		if len(other) == 0 {
			want = min(searchFrom, len(units))
		}
		for i := searchFrom; want < 0 && i+len(other) <= len(units); i++ {
			if slices.Equal(units[i:i+len(other)], other) {
				want = i
			}
		}
		if got := jsonx.IndexOf(s, o, searchFrom); got != want {
			t.Fatalf("IndexOf(%x, %x, %d) = %d, want %d", units, other, searchFrom, got, want)
		}
	}
}

func TestTrimAndWellFormed(t *testing.T) {
	if got := jsonx.Trim("\uFEFF\u00A0\v x\u0085 \u2029"); got != "x\u0085" {
		t.Errorf("Trim = %q", got)
	}
	if got := jsonx.ToWellFormed("퟿\xED\xA0\x80x\xED\xBF\xBF"); got != "퟿\uFFFDx\uFFFD" {
		t.Errorf("ToWellFormed = %q", got)
	}
	for _, truncated := range []string{"\xED", "a\xED\xA0", "\xED\xED"} {
		if got := jsonx.ToWellFormed(truncated); got != truncated {
			t.Errorf("ToWellFormed(%q) = %q", truncated, got)
		}
	}
}

func TestIndexOfEmptyInsidePair(t *testing.T) {
	if got := jsonx.IndexOf("😀", "", 1); got != 1 {
		t.Errorf("got %d, want 1", got)
	}
}

func TestBadEscapeMessage(t *testing.T) {
	parse := func(text string) error { _, err := jsonx.Parse(text); return err }
	rawNumber := func(text string) error { _, err := jsonx.RawNumber(text); return err }
	for _, test := range []struct{ text, want string }{
		{`"\中"`, `Unexpected token '中', ""\中"" is not valid JSON`},
		{`"\Ā"`, `Unexpected token 'Ā', ""\Ā"" is not valid JSON`},
		{`"\😀"`, "Unexpected token '\xED\xA0\xBD', \"\"\\😀\"\" is not valid JSON"},
		{`"\ÿ"`, "Bad escaped character in JSON at position 2 (line 1 column 3)"},
		{`"\x"`, "Bad escaped character in JSON at position 2 (line 1 column 3)"},
	} {
		for name, read := range map[string]func(string) error{"Parse": parse, "RawNumber": rawNumber} {
			var syntaxError *jsonx.SyntaxError
			if err := read(test.text); !errors.As(err, &syntaxError) || err.Error() != test.want {
				t.Errorf("%s(%s): got %v, want %s", name, test.text, err, test.want)
			}
		}
	}
}

func TestCloneOfBytes(t *testing.T) {
	data := []byte{7, 8}
	clone, ok := jsonx.Clone(data).(*jsonx.Object)
	if !ok || encode(t, clone) != `{"0":7,"1":8}` {
		t.Fatalf("got %v", clone)
	}
	clone.Set("0", nil)
	nested := jsonx.Clone(jsonx.NewArray(make([]byte, 40))).(*jsonx.Array).At(0).(*jsonx.Object)
	nested.Set("39", "last")
	if data[0] != 7 || nested.Len() != 40 || nested.Field("39") != "last" {
		t.Errorf("source %v, nested %s", data, encode(t, nested))
	}
}

func TestEncodeRejectsCycles(t *testing.T) {
	cycle := jsonx.NewObject()
	cycle.Set("a", jsonx.NewArray(jsonx.Int(1), cycle))
	var typeError *jsonx.TypeError
	if _, err := jsonx.Encode(cycle); !errors.As(err, &typeError) || err.Error() != "Converting circular structure to JSON" {
		t.Errorf("Encode: %v", err)
	}
	if _, err := jsonx.NewReplayableBody(cycle, nil); !errors.As(err, &typeError) {
		t.Errorf("NewReplayableBody: %v", err)
	}
	direct := jsonx.NewArray(strings.Repeat("x", 2000))
	direct.Append(direct)
	if chunks, err := encodeChunks(direct); len(chunks) > 0 || !errors.As(err, &typeError) || err.Error() != "Converting circular structure to JSON" {
		t.Errorf("EncodeChunks: %d chunks, %v", len(chunks), err)
	}
	// The cycle closes far below the levels compared one by one.
	bottom := jsonx.NewArray()
	top := bottom
	for range 100 {
		top = jsonx.NewArray(top)
	}
	bottom.Append(top)
	if _, err := jsonx.Encode(jsonx.NewArray(top)); !errors.As(err, &typeError) {
		t.Errorf("deep cycle: %v", err)
	}
	// Deep nesting with a value repeated on separate branches is not a cycle.
	shared := jsonx.NewArray()
	var deep jsonx.Value = shared
	for range 1000 {
		deep = jsonx.NewArray(deep, shared, shared)
	}
	if _, err := jsonx.Encode(deep); err != nil {
		t.Errorf("repeated value: %v", err)
	}
}

func TestEncodeChunksIsBoundedAndStoppable(t *testing.T) {
	items := make([]jsonx.Value, 0, 20000)
	for i := range 20000 {
		items = append(items, jsonx.Int(int64(i)))
	}
	value := jsonx.NewArray(jsonx.NewArray(items...), strings.Repeat("\x01", 200000))
	size := 0
	for chunk, err := range jsonx.EncodeChunks(value) {
		if err != nil || len(chunk) > 6*32768 {
			t.Fatalf("chunk of %d bytes, %v", len(chunk), err)
		}
		size += len(chunk)
	}
	if want := len(encode(t, value)); size != want {
		t.Errorf("%d bytes in chunks, want %d", size, want)
	}
	for range jsonx.EncodeChunks(value) {
		break
	}
}

func TestEncodeChunksCountsUTF16Units(t *testing.T) {
	for _, test := range []struct {
		value *jsonx.Array
		want  []int
	}{
		{jsonx.NewArray(strings.Repeat("中", 16380), "x", strings.Repeat("中", 10)), []int{49147, 34}},
		{jsonx.NewArray(strings.Repeat("中", 15000)), []int{45004}},
	} {
		chunks, err := encodeChunks(test.value)
		var lengths []int
		for _, chunk := range chunks {
			lengths = append(lengths, len(chunk))
		}
		if err != nil || !slices.Equal(lengths, test.want) {
			t.Errorf("chunk lengths %v, %v; want %v", lengths, err, test.want)
		}
	}
}

func benchmarkBody() string {
	message := `{"role":"user","content":[{"type":"text","text":"line one\nline \"two\" 中文"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` +
		strings.Repeat("QUJD", 5000) + `"}}],"index":12345}`
	return `{"model":"m","messages":[` + strings.Repeat(message+",", 499) + message + `]}`
}

func BenchmarkParse(b *testing.B) {
	body := benchmarkBody()
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := jsonx.Parse(body); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEncode(b *testing.B) {
	body := benchmarkBody()
	value, _ := jsonx.Parse(body)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := jsonx.Encode(value); err != nil {
			b.Fatal(err)
		}
	}
}

func TestExplicitUndefined(t *testing.T) {
	obj := jsonx.NewObject()
	obj.Define("first", jsonx.Undefined)
	obj.Set("a", true)
	obj.Define("middle", jsonx.Undefined)
	obj.Set("b", nil)
	obj.Define("last", jsonx.Undefined)
	copy := jsonx.Clone(obj).(*jsonx.Object)
	if v, ok := copy.Get("middle"); !ok || v != jsonx.Undefined {
		t.Fatal("lost own property")
	}
	if got := encode(t, copy); got != `{"a":true,"b":null}` {
		t.Fatal(got)
	}
	obj.Set("first", jsonx.Undefined)
	if obj.Has("first") || !copy.Has("first") {
		t.Fatal("Set must remove the property only on its receiver")
	}
}

func TestDeferredPropertyError(t *testing.T) {
	failure := jsonx.TypeErrorf("1 is not a valid property name")
	props := jsonx.NewInsertionOrderedObjectWithError(failure)
	props.Set("1", "value")
	if props.Field("1") != "value" {
		t.Fatal("direct read failed")
	}
	for _, v := range []jsonx.Value{props, props.ShallowCopy(), jsonx.NewObject(jsonx.M("nested", props))} {
		if _, err := jsonx.Encode(v); err != failure {
			t.Fatal(err)
		}
		if _, err := jsonx.NewReplayableBody(v, nil); err != failure {
			t.Fatal(err)
		}
		var got error
		for _, err := range jsonx.EncodeChunks(v) {
			got = err
		}
		if got != failure {
			t.Fatal(got)
		}
	}
}

func TestMatchInlineDataURLPrefixNonText(t *testing.T) {
	t.Parallel()
	const firstRead, nullChunks, undefinedChunks = "Cannot read properties of undefined (reading '0')", "Cannot read properties of null (reading 'chunks')", "Cannot read properties of undefined (reading 'chunks')"
	for name, test := range map[string]struct {
		value jsonx.Value
		want  string
	}{
		"number":      {jsonx.Float(5), firstRead},
		"boolean":     {true, firstRead},
		"object":      {jsonx.NewObject(), firstRead},
		"null":        {nil, nullChunks},
		"undefined":   {jsonx.Undefined, undefinedChunks},
		"null chunks": {jsonx.NewObject(jsonx.M("chunks", nil)), "Cannot read properties of null (reading '0')"},
		"number text": {
			jsonx.NewObject(jsonx.M("chunks", jsonx.NewArray(jsonx.NewObject(jsonx.M("kind", "inline"), jsonx.M("text", jsonx.Float(5)))))),
			"first.text.indexOf is not a function",
		},
		"null text": {
			jsonx.NewObject(jsonx.M("chunks", jsonx.NewArray(jsonx.NewObject(jsonx.M("kind", "inline"), jsonx.M("text", nil))))),
			"Cannot read properties of null (reading 'indexOf')",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, ok, err := jsonx.MatchInlineDataURLPrefix(test.value)
			var typeError *jsonx.TypeError
			if ok || !errors.As(err, &typeError) || err.Error() != test.want {
				t.Errorf("got %v, %v", ok, err)
			}
		})
	}
	value := jsonx.NewObject(jsonx.M("chunks", jsonx.NewArray(jsonx.NewObject(jsonx.M("kind", "inline"), jsonx.M("text", "data:image/png;base64,")))))
	match, ok, err := jsonx.MatchInlineDataURLPrefix(value)
	if err != nil || !ok || match.Header != "data:image/png;base64," || match.MimeType != "image/png" || match.Rest != "" {
		t.Errorf("got %+v, %v, %v", match, ok, err)
	}
}

func TestParseDetached(t *testing.T) {
	text := strings.Clone("{\"item\":[\"keep\",1.0000]}")
	v, err := jsonx.ParseDetached(text)
	if err != nil {
		t.Fatal(err)
	}
	if got := encode(t, v); got != text {
		t.Fatalf("round trip: %s", got)
	}
	obj := v.(*jsonx.Object)
	arr, _ := obj.Array("item")
	for _, token := range []string{obj.Keys()[0], arr.At(0).(string), arr.At(1).(jsonx.Number).String()} {
		if unsafe.StringData(token) == unsafe.StringData(text[strings.Index(text, token):]) {
			t.Errorf("%q still references the input", token)
		}
	}
}
