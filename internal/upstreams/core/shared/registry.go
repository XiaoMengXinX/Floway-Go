package shared

import (
	"fmt"
	"slices"
	"sync"
)

// Registration is an entry of a [LayeredRegistry], typically a pointer. Entries
// are the same if they are equal.
type Registration interface {
	comparable
	UpstreamKind() string
}

// Listener is told about changes of a [LayeredRegistry]. An error of Notify
// keeps later listeners from being told and is returned by the method that made
// the change, which remains in effect.
type Listener struct{ Notify func() error }

// LayeredRegistry maps kinds of upstreams to registrations: builtin ones, and
// overlays of plugins that add kinds or replace builtin ones. A kind belongs to
// at most one plugin. Listeners run outside the lock and may reenter the registry.
// Concurrent changes can notify the same listener concurrently.
type LayeredRegistry[R Registration] struct {
	entryLabel, registryLabel string

	mu        sync.RWMutex
	version   int
	builtins  []R
	overlays  []overlay[R] // none is empty
	listeners []*Listener
}

type overlay[R Registration] struct {
	pluginID      string
	registrations []R
}

// NewLayeredRegistry returns an empty registry. The labels name an entry and the
// registry in errors.
func NewLayeredRegistry[R Registration](entryLabel, registryLabel string) *LayeredRegistry[R] {
	return &LayeredRegistry[R]{entryLabel: entryLabel, registryLabel: registryLabel}
}

func indexKind[R Registration](registrations []R, kind string) int {
	return slices.IndexFunc(registrations, func(r R) bool { return r.UpstreamKind() == kind })
}

// change runs modify exclusively and notifies the listeners if it made a change.
func (g *LayeredRegistry[R]) change(modify func() (changed bool, err error)) (bool, error) {
	g.mu.Lock()
	changed, err := modify()
	var listeners []*Listener
	if changed {
		g.version++
		listeners = slices.Clone(g.listeners)
	}
	g.mu.Unlock()
	if err != nil {
		return false, err
	}
	for _, listener := range listeners {
		if err := listener.Notify(); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

// withBuiltin returns builtins with r unless it is there already.
func (g *LayeredRegistry[R]) withBuiltin(builtins []R, r R) ([]R, error) {
	kind := r.UpstreamKind()
	if err := AssertUpstreamKind(kind); err != nil {
		return nil, err
	}
	if i := indexKind(builtins, kind); i < 0 {
		return append(builtins, r), nil
	} else if builtins[i] != r {
		return nil, fmt.Errorf("%s \"%s\" is already registered in %s", g.entryLabel, kind, g.registryLabel)
	}
	return builtins, nil
}

// RegisterBuiltin adds a builtin entry. Adding the same one again has no effect.
func (g *LayeredRegistry[R]) RegisterBuiltin(r R) error {
	_, err := g.change(func() (bool, error) {
		builtins, err := g.withBuiltin(g.builtins, r)
		if err != nil {
			return false, err
		}
		added := len(builtins) > len(g.builtins)
		g.builtins = builtins
		return added, nil
	})
	return err
}

// Find returns the entry for kind.
func (g *LayeredRegistry[R]) Find(kind string) (R, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if o, i := g.findOverlay(kind); i >= 0 {
		return g.overlays[o].registrations[i], true
	}
	if i := indexKind(g.builtins, kind); i >= 0 {
		return g.builtins[i], true
	}
	var none R
	return none, false
}

// findOverlay returns the position of kind in the overlays; i is -1 if there is
// none.
func (g *LayeredRegistry[R]) findOverlay(kind string) (o, i int) {
	for o, overlay := range g.overlays {
		if i := indexKind(overlay.registrations, kind); i >= 0 {
			return o, i
		}
	}
	return -1, -1
}

// Get is [LayeredRegistry.Find] with an error for a missing entry.
func (g *LayeredRegistry[R]) Get(kind string) (R, error) {
	r, ok := g.Find(kind)
	if !ok {
		return r, fmt.Errorf("%s \"%s\" is not registered in %s", g.entryLabel, kind, g.registryLabel)
	}
	return r, nil
}

// Has reports whether there is an entry for kind.
func (g *LayeredRegistry[R]) Has(kind string) bool {
	_, ok := g.Find(kind)
	return ok
}

// IsBuiltin reports whether there is a builtin entry for kind, even if a plugin
// replaces it.
func (g *LayeredRegistry[R]) IsBuiltin(kind string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return indexKind(g.builtins, kind) >= 0
}

// List returns the entries in effect: first the builtin kinds, then those that
// plugins add.
func (g *LayeredRegistry[R]) List() []R {
	g.mu.RLock()
	defer g.mu.RUnlock()
	list := append([]R{}, g.builtins...)
	for _, overlay := range g.overlays {
		for _, r := range overlay.registrations {
			if i := indexKind(g.builtins, r.UpstreamKind()); i >= 0 {
				list[i] = r
			} else {
				list = append(list, r)
			}
		}
	}
	return list
}

// Kinds returns the kinds of [LayeredRegistry.List].
func (g *LayeredRegistry[R]) Kinds() []string {
	list := g.List()
	kinds := make([]string, len(list))
	for i, r := range list {
		kinds[i] = r.UpstreamKind()
	}
	return kinds
}

// PluginOwner returns the plugin that provides the entry for kind.
func (g *LayeredRegistry[R]) PluginOwner(kind string) (pluginID string, ok bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	o, _ := g.findOverlay(kind)
	if o < 0 {
		return "", false
	}
	return g.overlays[o].pluginID, true
}

func (g *LayeredRegistry[R]) indexPlugin(pluginID string) int {
	return slices.IndexFunc(g.overlays, func(o overlay[R]) bool { return o.pluginID == pluginID })
}

// SetPluginOverlay replaces the entries of a plugin and reports whether that is
// a change. Nothing happens if one of them is invalid.
func (g *LayeredRegistry[R]) SetPluginOverlay(pluginID string, registrations []R) (bool, error) {
	return g.change(func() (bool, error) {
		for i, r := range registrations {
			kind := r.UpstreamKind()
			if err := AssertUpstreamKind(kind); err != nil {
				return false, err
			}
			if indexKind(registrations[:i], kind) >= 0 {
				return false, fmt.Errorf("Plugin \"%s\" registers duplicate %s \"%s\"", pluginID, g.entryLabel, kind)
			}
			if o, _ := g.findOverlay(kind); o >= 0 && g.overlays[o].pluginID != pluginID {
				return false, fmt.Errorf("%s \"%s\" from plugin \"%s\" conflicts with plugin \"%s\"",
					g.entryLabel, kind, pluginID, g.overlays[o].pluginID)
			}
		}
		if len(registrations) == 0 {
			return g.removeOverlay(pluginID), nil
		}
		current := g.indexPlugin(pluginID)
		if current < 0 {
			g.overlays = append(g.overlays, overlay[R]{pluginID, slices.Clone(registrations)})
			return true, nil
		}
		if slices.Equal(g.overlays[current].registrations, registrations) {
			return false, nil
		}
		g.overlays[current].registrations = slices.Clone(registrations)
		return true, nil
	})
}

func (g *LayeredRegistry[R]) removeOverlay(pluginID string) bool {
	i := g.indexPlugin(pluginID)
	if i < 0 {
		return false
	}
	g.overlays = slices.Delete(g.overlays, i, i+1)
	return true
}

// ClearPluginOverlay removes the entries of a plugin and reports whether it had
// any.
func (g *LayeredRegistry[R]) ClearPluginOverlay(pluginID string) (bool, error) {
	return g.change(func() (bool, error) { return g.removeOverlay(pluginID), nil })
}

// Subscribe registers a listener for later changes, at most once. A listener
// removed while a change is being announced still hears of that change.
func (g *LayeredRegistry[R]) Subscribe(listener *Listener) (unsubscribe func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !slices.Contains(g.listeners, listener) {
		g.listeners = append(g.listeners, listener)
	}
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.listeners = slices.DeleteFunc(g.listeners, func(other *Listener) bool { return other == listener })
	}
}

// Version returns the number of changes so far.
func (g *LayeredRegistry[R]) Version() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.version
}

// ClearPluginOverlaysForTesting removes the entries of all plugins.
func (g *LayeredRegistry[R]) ClearPluginOverlaysForTesting() (bool, error) {
	return g.change(func() (bool, error) {
		had := len(g.overlays) > 0
		g.overlays = nil
		return had, nil
	})
}

// ReplaceAllBuiltinsForTesting replaces the builtin entries, removes those of
// plugins and returns the former builtin entries.
func (g *LayeredRegistry[R]) ReplaceAllBuiltinsForTesting(registrations []R) ([]R, error) {
	var former []R
	_, err := g.change(func() (bool, error) {
		var builtins []R
		for _, r := range registrations {
			var err error
			if builtins, err = g.withBuiltin(builtins, r); err != nil {
				return false, err
			}
		}
		former = g.builtins
		g.builtins, g.overlays = builtins, nil
		return true, nil
	})
	return former, err
}
