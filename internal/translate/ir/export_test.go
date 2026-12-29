package ir

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

type Lifecycle = lifecycle

var (
	NewLifecycle     = newLifecycle
	RecordOwnerPaths = recordOwnerPaths
)

func (l *lifecycle) OpenUnit(units []Unit)        { l.openUnit(units) }
func (l *lifecycle) CloseUnit(units []Unit) error { return l.closeUnit(units) }
func (l *lifecycle) RequireWritable(units []Unit, path Path) error {
	return l.requireWritable(units, path)
}
func (l *lifecycle) RequireFinishable() error { return l.requireFinishable() }
func (l *lifecycle) IsOpen(path Path) bool    { return l.isOpen(path) }
func (l *lifecycle) IsClosed(path Path) bool  { return l.isClosed(path) }

// Resolved describes a schema node and the units around it.
type Resolved struct {
	Kind           string
	Append, Absent bool
	Units          []Unit
}

func ResolvePath(path Path, root *jsonx.Object) (Resolved, bool) {
	node, units, ok := resolvePath(path, root)
	if !ok {
		return Resolved{}, false
	}
	return Resolved{string(node.kind), node.append, node.absent, units}, true
}
