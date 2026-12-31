package core

import (
	"fmt"
	"sync"
)

type ContributionEntry[T comparable] struct {
	ID    string
	Value T
}

type RegisteredContribution[T comparable] struct {
	PluginID string
	ContributionEntry[T]
}

type ContributionRegistry[T comparable] struct {
	namespace string
	mu        sync.RWMutex
	byID      map[string]RegisteredContribution[T]
	byPlugin  map[string]map[string]T
}

var contributionRegistries sync.Map

// GetUpstreamContributionRegistry shares a namespace among plugins. Each namespace
// has a single value type, chosen by the contribution's owner.
func GetUpstreamContributionRegistry[T comparable](namespace string) *ContributionRegistry[T] {
	r, _ := contributionRegistries.LoadOrStore(namespace, &ContributionRegistry[T]{
		namespace: namespace,
		byID:      make(map[string]RegisteredContribution[T]),
		byPlugin:  make(map[string]map[string]T),
	})
	return r.(*ContributionRegistry[T])
}

func (r *ContributionRegistry[T]) Find(id string) (RegisteredContribution[T], bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.byID[id]
	return entry, ok
}

func (r *ContributionRegistry[T]) PluginEntryCount(pluginID string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.byPlugin[pluginID])
}

func sameOverlay[T comparable](previous map[string]T, entries []ContributionEntry[T], sameValue func(T, T) bool) bool {
	if len(previous) != len(entries) {
		return false
	}
	for _, e := range entries {
		old, ok := previous[e.ID]
		if !ok {
			return false
		}
		if sameValue != nil {
			if !sameValue(old, e.Value) {
				return false
			}
		} else if old != e.Value {
			return false
		}
	}
	return true
}

// SetPluginOverlay validates the whole batch before replacing any entries.
// sameValue runs under the registry lock and must not call back into the registry.
func (r *ContributionRegistry[T]) SetPluginOverlay(pluginID string, entries []ContributionEntry[T], sameValue func(T, T) bool) (bool, error) {
	if len(entries) == 0 {
		return r.ClearPluginOverlay(pluginID), nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	next := make(map[string]T, len(entries))
	for _, entry := range entries {
		if _, exists := next[entry.ID]; exists {
			return false, fmt.Errorf(`Plugin "%s" registers duplicate "%s" contribution "%s".`, pluginID, r.namespace, entry.ID)
		}
		if old, exists := r.byID[entry.ID]; exists && old.PluginID != pluginID {
			return false, fmt.Errorf(`"%s" contribution "%s" conflicts with plugin "%s".`, r.namespace, entry.ID, old.PluginID)
		}
		next[entry.ID] = entry.Value
	}
	if sameOverlay(r.byPlugin[pluginID], entries, sameValue) {
		return false, nil
	}
	r.clearPlugin(pluginID)
	r.byPlugin[pluginID] = next
	for _, entry := range entries {
		r.byID[entry.ID] = RegisteredContribution[T]{pluginID, entry}
	}
	return true, nil
}

func (r *ContributionRegistry[T]) clearPlugin(pluginID string) bool {
	entries, ok := r.byPlugin[pluginID]
	for id := range entries {
		delete(r.byID, id)
	}
	delete(r.byPlugin, pluginID)
	return ok
}

func (r *ContributionRegistry[T]) ClearPluginOverlay(pluginID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.clearPlugin(pluginID)
}

func (r *ContributionRegistry[T]) ResetForTesting() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.byID)
	clear(r.byPlugin)
}
