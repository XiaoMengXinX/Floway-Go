package lowering

// AllocateName exposes the choice of names for lowered tools. It adds the result
// to taken.
func AllocateName(name string, functionNames, taken map[string]bool) string {
	set := func(names map[string]bool) nameSet {
		set := nameSet{}
		for name := range names {
			set[name] = true
		}
		return set
	}
	lowered, _ := allocateLoweredCustomToolName(name, set(functionNames), set(taken))
	taken[lowered.(string)] = true
	return lowered.(string)
}
