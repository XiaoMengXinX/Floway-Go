package ir

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type nodeKind string

const (
	stringNode   nodeKind = "string"
	numberNode   nodeKind = "number"
	nullableNode nodeKind = "nullable"
	arrayNode    nodeKind = "array"
	objectNode   nodeKind = "object"
	unionNode    nodeKind = "union"
	// An opaque value is only replaced as a whole.
	opaqueNode nodeKind = "opaque"
)

// schemaNode describes a value of the document.
type schemaNode struct {
	kind   nodeKind
	append bool        // string: grows by appending
	absent bool        // string: may be Absent
	of     *schemaNode // nullable, array
	unit   UnitKind    // object, union: a unit, or ""

	fields        []schemaField // object, in the order in which they are checked
	requiresAnyOf []string      // object

	discriminant string                 // union
	cases        map[string]*schemaNode // union
}

type schemaField struct {
	name     string
	node     *schemaNode
	optional bool
}

func (n *schemaNode) field(name string) *schemaNode {
	at := slices.IndexFunc(n.fields, func(f schemaField) bool { return f.name == name })
	if at < 0 {
		return nil
	}
	return n.fields[at].node
}

func nullable(of *schemaNode) *schemaNode { return &schemaNode{kind: nullableNode, of: of} }
func array(of *schemaNode) *schemaNode    { return &schemaNode{kind: arrayNode, of: of} }

func object(fields ...schemaField) *schemaNode {
	return &schemaNode{kind: objectNode, fields: fields}
}

func required(name string, node *schemaNode) schemaField { return schemaField{name: name, node: node} }
func optional(name string, node *schemaNode) schemaField { return schemaField{name, node, true} }

var (
	stringSchema       = &schemaNode{kind: stringNode}
	appendStringSchema = &schemaNode{kind: stringNode, append: true}
	absentStringSchema = &schemaNode{kind: stringNode, absent: true}
	numberSchema       = &schemaNode{kind: numberNode}
	opaqueSchema       = &schemaNode{kind: opaqueNode}

	partSchema = &schemaNode{
		kind: unionNode, unit: PartUnit, discriminant: "type",
		cases: map[string]*schemaNode{
			"text": object(
				required("text", appendStringSchema),
				optional("annotations", nullable(array(opaqueSchema))),
			),
			"refusal": object(required("refusal", appendStringSchema)),
			"image": object(required("image", object(
				required("data", stringSchema),
				optional("media_type", stringSchema),
			))),
			"audio": object(required("audio", &schemaNode{
				kind: objectNode,
				fields: []schemaField{
					optional("data", appendStringSchema),
					optional("transcript", appendStringSchema),
					optional("media_type", stringSchema),
				},
				requiresAnyOf: []string{"data", "transcript"},
			})),
		},
	}

	itemSchema = &schemaNode{
		kind: unionNode, unit: ItemUnit, discriminant: "type",
		cases: map[string]*schemaNode{
			"message": object(required("content", array(partSchema))),
			"reasoning": object(
				optional("summary", array(appendStringSchema)),
				optional("content", array(appendStringSchema)),
			),
			"function_call":    callSchema("arguments"),
			"custom_tool_call": callSchema("input"),
		},
	}

	logprobsSchema = nullable(array(&schemaNode{
		kind: unionNode, discriminant: "scope",
		cases: map[string]*schemaNode{
			"choice": object(required("tokens", array(opaqueSchema))),
			"text_part": object(
				required("item_index", numberSchema),
				required("content_index", numberSchema),
				required("tokens", array(opaqueSchema)),
			),
		},
	}))

	choiceSchema = &schemaNode{
		kind: objectNode, unit: ChoiceUnit,
		fields: []schemaField{
			required("items", array(itemSchema)),
			optional("refusal_details", object(
				required("category", nullable(stringSchema)),
				required("explanation", nullable(stringSchema)),
			)),
			optional("logprobs", logprobsSchema),
		},
	}

	usageSchema = object(
		optional("input_tokens_inclusive", numberSchema),
		optional("output_tokens_inclusive", numberSchema),
		optional("total_tokens", numberSchema),
		optional("cached_input_tokens", numberSchema),
		optional("cache_creation_input_tokens", numberSchema),
		optional("reasoning_tokens", numberSchema),
		optional("input_audio_tokens", numberSchema),
		optional("input_image_tokens", numberSchema),
		optional("input_text_tokens", numberSchema),
		optional("output_audio_tokens", numberSchema),
		optional("output_text_tokens", numberSchema),
	)

	outputSchema = object(
		required("choices", array(choiceSchema)),
		optional("model", stringSchema),
		optional("service_tier", stringSchema),
		optional("usage", usageSchema),
	)
)

func callSchema(text string) *schemaNode {
	return object(
		optional("call_id", absentStringSchema),
		required("name", stringSchema),
		optional("namespace", nullable(stringSchema)),
		required(text, appendStringSchema),
	)
}

func (n *schemaNode) withoutNull() *schemaNode {
	if n.kind == nullableNode {
		return n.of
	}
	return n
}

// variant returns the node that describes the members of value, which is nil if
// n is a union and the discriminant of value is missing or unknown.
func (n *schemaNode) variant(value jsonx.Value) *schemaNode {
	n = n.withoutNull()
	if n.kind != unionNode {
		return n
	}
	object, _ := value.(*jsonx.Object)
	name, _ := object.String(n.discriminant)
	return n.cases[name]
}

// child returns the node of a member of value, or nil. The discriminant of a
// union is known even while value does not exist.
func (n *schemaNode) child(key any, value jsonx.Value) *schemaNode {
	if union := n.withoutNull(); union.kind == unionNode && key == any(union.discriminant) {
		return stringSchema
	}
	node := n.variant(value)
	if node == nil {
		return nil
	}
	switch key := key.(type) {
	case int:
		if node.kind == arrayNode {
			return node.of
		}
	case string:
		if node.kind == objectNode {
			return node.field(key)
		}
	}
	return nil
}

// resolvePath returns the schema of the value at path and the units that the
// path enters, from the outside in and including the value itself. ok is false
// if the schema has no such path given the variants present in root.
func resolvePath(path Path, root *jsonx.Object) (node *schemaNode, units []Unit, ok bool) {
	node = outputSchema
	var value jsonx.Value = root
	for i, key := range path {
		node = node.child(key, value)
		if node == nil {
			return nil, nil, false
		}
		value = member(value, key)
		if node.unit != "" {
			units = append(units, Unit{node.unit, path[: i+1 : i+1]})
		}
	}
	return node, units, true
}
