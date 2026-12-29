package ir

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// lifecycle tracks which units are open. Units are given as the chain from the
// outermost one to the unit in question.
type lifecycle struct {
	open         map[string]bool
	closed       map[string]bool
	openChildren map[string]int
}

func newLifecycle() *lifecycle {
	return &lifecycle{open: map[string]bool{}, closed: map[string]bool{}, openChildren: map[string]int{}}
}

func (l *lifecycle) requireWritable(units []Unit, path Path) error {
	for _, unit := range units {
		if l.isClosed(unit.Path) {
			return jsonx.TypeErrorf("output IR write targets a closed %s: %s", unit.Kind, path.Key())
		}
	}
	return nil
}

func (l *lifecycle) openUnit(units []Unit) {
	l.open[units[len(units)-1].Path.Key()] = true
	if len(units) > 1 {
		l.openChildren[units[len(units)-2].Path.Key()]++
	}
}

func (l *lifecycle) closeUnit(units []Unit) error {
	unit := units[len(units)-1]
	key := unit.Path.Key()
	if !l.open[key] {
		return jsonx.TypeErrorf("output IR %s is not open: %s", unit.Kind, key)
	}
	delete(l.open, key)
	if l.openChildren[key] > 0 {
		return jsonx.TypeErrorf("output IR %s ended with an open unit inside it: %s", unit.Kind, key)
	}
	l.closed[key] = true
	if len(units) > 1 {
		l.openChildren[units[len(units)-2].Path.Key()]--
	}
	return nil
}

func (l *lifecycle) requireFinishable() error {
	if len(l.open) > 0 {
		return jsonx.TypeErrorf("output IR finish arrived with open units")
	}
	return nil
}

func (l *lifecycle) isOpen(path Path) bool   { return l.open[path.Key()] }
func (l *lifecycle) isClosed(path Path) bool { return l.closed[path.Key()] }
