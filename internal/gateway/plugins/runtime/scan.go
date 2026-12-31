package runtime

import (
	_ "embed"
	"fmt"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"modernc.org/quickjs"
)

//go:embed third_party/acorn-8.19.2/dist/acorn.js
var acorn string

// The parser owns one realm. Only the parser and this fixed wrapper run in it.
var parser struct {
	sync.Mutex
	vm *quickjs.VM
}

func parseModule(source string) (*jsonx.Object, error) {
	parser.Lock()
	defer parser.Unlock()
	if parser.vm == nil {
		vm, err := quickjs.NewVM()
		if err != nil {
			return nil, err
		}
		vm.SetWTF8(true)
		_, err = vm.Eval(acorn+"\n"+`
function parseModule(text) {
  try {
    const ast = acorn.parse(text, {ecmaVersion: "latest", sourceType: "module"});
    return JSON.stringify(ast, (key, value) => typeof value === "bigint" ? null : value);
  } catch (err) {
    return JSON.stringify({error: err.message});
  }
}`, quickjs.EvalGlobal)
		if err != nil {
			vm.Close()
			return nil, err
		}
		parser.vm = vm
	}
	v, err := parser.vm.Call("parseModule", source)
	if err != nil {
		return nil, err
	}
	tree, err := jsonx.Parse(v.(string))
	if err != nil {
		return nil, err
	}
	return tree.(*jsonx.Object), nil
}

func isEstreeNode(v any) bool {
	o, _ := v.(*jsonx.Object)
	_, ok := o.String("type")
	return ok
}

var astMetadataKeys = map[string]bool{"type": true, "start": true, "end": true, "loc": true, "range": true}
var skippedTLASubtreeTypes = map[string]bool{"FunctionDeclaration": true, "FunctionExpression": true, "ArrowFunctionExpression": true, "StaticBlock": true}

func walkAST(v any, visit func(*jsonx.Object) bool) {
	if list, ok := v.(*jsonx.Array); ok {
		for _, child := range list.All() {
			walkAST(child, visit)
		}
		return
	}
	if !isEstreeNode(v) {
		return
	}
	node := v.(*jsonx.Object)
	if !visit(node) {
		return
	}
	for k, child := range node.All() {
		if !astMetadataKeys[k] {
			walkAST(child, visit)
		}
	}
}

func detectTopLevelAwait(root *jsonx.Object) bool {
	found := false
	var visit func(*jsonx.Object) bool
	visit = func(node *jsonx.Object) bool {
		kind := str(node, "type")
		if found || skippedTLASubtreeTypes[kind] {
			return false
		}
		switch kind {
		case "PropertyDefinition", "MethodDefinition":
			if node.Field("computed") == true {
				walkAST(node.Field("key"), visit)
			}
			walkAST(node.Field("decorators"), visit)
			return false
		case "AwaitExpression":
			found = true
		case "ForOfStatement":
			found = node.Field("await") == true
		case "VariableDeclaration":
			found = node.Field("kind") == "await using"
		}
		return !found
	}
	walkAST(root, visit)
	return found
}

func readStringSourceValue(node *jsonx.Object) (string, bool) {
	source := obj(node, "source")
	if source.Field("type") != "Literal" {
		return "", false
	}
	return source.String("value")
}

func requireStringSourceValue(node *jsonx.Object) string {
	s, ok := readStringSourceValue(node)
	if !ok {
		panic("Expected string literal source on " + str(node, "type"))
	}
	return s
}

func readStaticSpecifier(node *jsonx.Object) (string, bool) {
	source := obj(node, "source")
	if source.Field("type") != "TemplateLiteral" {
		return readStringSourceValue(node)
	}
	quasis := arr(source, "quasis")
	if arr(source, "expressions").Len() != 0 || quasis.Len() != 1 {
		return "", false
	}
	return obj(quasis.At(0).(*jsonx.Object), "value").String("cooked")
}

func scanImport(node *jsonx.Object, path string) *jsonx.Object {
	var kind, s, message string
	known := true
	switch node.Field("type") {
	case "ImportDeclaration":
		kind = "static-import"
		s = requireStringSourceValue(node)
	case "ExportAllDeclaration":
		kind = "export-all"
		s = requireStringSourceValue(node)
	case "ExportNamedDeclaration":
		kind = "export-named"
		s, known = readStringSourceValue(node)
		if !known {
			return nil
		}
	case "ImportExpression":
		kind = "dynamic-import"
		s, known = readStaticSpecifier(node)
		label := "import() expression"
		if known {
			label = "import(\"" + s + "\")"
		}
		message = fmt.Sprintf("Disallowed dynamic %s in \"%s\". Plugins must not use dynamic import().", label, path)
	default:
		return nil
	}
	if kind != "dynamic-import" {
		label := "re-export"
		if kind == "static-import" {
			label = "static import"
		}
		message = fmt.Sprintf("Disallowed %s from \"%s\" in \"%s\". Plugins must resolve host dependencies via the injected host import function.", label, s, path)
	}
	d := jsonx.NewObject(jsonx.M("kind", kind))
	if known {
		d.Set("specifier", s)
	}
	d.Set("message", message)
	return d
}

func ScanPluginEntryModule(path, source string) *jsonx.Object {
	scan, _ := scanEntry(path, source)
	return scan
}

func scanEntry(path, source string) (*jsonx.Object, bool) {
	missingSetup := false
	syntax, imports := jsonx.NewArray(), jsonx.NewArray()
	out := jsonx.NewObject(jsonx.M("syntaxErrors", syntax), jsonx.M("disallowedImports", imports), jsonx.M("hasTopLevelAwait", false), jsonx.M("hasDefaultFactory", false))
	root, err := parseModule(source)
	if err != nil {
		syntax.Append(err.Error())
		return out, missingSetup
	}
	if msg, ok := root.String("error"); ok {
		syntax.Append(msg)
		return out, missingSetup
	}
	for _, v := range arr(root, "body").All() {
		node := v.(*jsonx.Object)
		if node.Field("type") == "ExportDefaultDeclaration" {
			f := obj(node, "declaration")
			switch f.Field("type") {
			case "ArrowFunctionExpression", "FunctionExpression", "FunctionDeclaration":
				syncFactory := f.Field("async") == false && f.Field("generator") == false
				out.Set("hasDefaultFactory", syncFactory)
				missingSetup = syncFactory && factoryOmitsSetup(obj(f, "body"))
			}
		}
		walkAST(node, func(n *jsonx.Object) bool {
			if item := scanImport(n, path); item != nil {
				imports.Append(item)
			}
			return true
		})
	}
	out.Set("hasTopLevelAwait", detectTopLevelAwait(root))
	return out, missingSetup
}

func diagnostic(side, code, message string, detail ...string) *jsonx.Object {
	d := jsonx.NewObject(jsonx.M("side", side), jsonx.M("severity", "error"), jsonx.M("code", code), jsonx.M("message", message))
	if len(detail) > 0 {
		d.Set("detail", detail[0])
	}
	return d
}

func AuditEntryModuleSource(side, path, source string) *jsonx.Array {
	scan, missingSetup := scanEntry(path, source)
	if syntax := arr(scan, "syntaxErrors"); syntax.Len() > 0 {
		msg := syntax.At(0).(string)
		return jsonx.NewArray(diagnostic(side, "LOAD_THROW", fmt.Sprintf("Syntax error in %s entry \"%s\": %s", side, path, msg), msg))
	}
	out := jsonx.NewArray()
	for _, v := range arr(scan, "disallowedImports").All() {
		item := v.(*jsonx.Object)
		d := diagnostic(side, "DISALLOWED_IMPORT", str(item, "message"))
		d.Set("packageName", item.Field("specifier"))
		d.Set("detail", path)
		out.Append(d)
	}
	if scan.Field("hasTopLevelAwait") == true {
		out.Append(diagnostic(side, "LOAD_THROW", "Top-level await is not allowed in plugin entries", path))
	}
	if scan.Field("hasDefaultFactory") == false {
		out.Append(diagnostic(side, "LOAD_THROW", fmt.Sprintf("Plugin %s entry \"%s\" must default-export a synchronous factory function.", side, path), path))
	}
	if missingSetup {
		out.Append(diagnostic(side, "LOAD_THROW", fmt.Sprintf(`Plugin %s entry "%s" factory must return an object with a named "setup" export (use "export const setup = ..." instead of "export default { setup }").`, side, path), path))
	}
	return out
}

// Report a missing export only when every return is statically conclusive.
func factoryOmitsSetup(body *jsonx.Object) bool {
	if body.Field("type") != "BlockStatement" {
		return literalOmitsSetup(body)
	}
	found, missing := false, true
	walkAST(body, func(node *jsonx.Object) bool {
		kind := str(node, "type")
		if skippedTLASubtreeTypes[kind] || !missing {
			return false
		}
		if kind == "ReturnStatement" {
			found = true
			missing = literalOmitsSetup(obj(node, "argument"))
			return false
		}
		return true
	})
	return found && missing
}

func literalOmitsSetup(node *jsonx.Object) bool {
	if node.Field("type") != "ObjectExpression" {
		return false
	}
	for _, v := range arr(node, "properties").All() {
		prop := v.(*jsonx.Object)
		if prop.Field("type") != "Property" {
			return false
		}
		key := obj(prop, "key")
		if key.Field("type") == "Literal" {
			if key.Field("value") == "setup" {
				return false
			}
		} else if prop.Field("computed") == true || key.Field("name") == "setup" {
			return false
		}
	}
	return true
}
