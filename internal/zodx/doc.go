// Package zodx validates JSON values with schemas that behave like those of
// Zod 4, down to the order, members and messages of the reported issues, which
// API clients can observe. docs/spec/zod-behavior.md describes the subset.
//
// Schemas are immutable values built by chaining, usually package variables:
//
//	var createKey = zodx.StrictObject(
//		zodx.F("name", zodx.String().Min(1, "name is required").Max(64)),
//		zodx.F("limit", zodx.Number().Int().NonNegative().ExactOptional()),
//		zodx.F("owner", zodx.Nullable(ownerSchema)),
//	).Refine(func(v jsonx.Value) bool { ... }, "limit needs an owner", "limit")
//
//	value, err := zodx.Parse(ctx, createKey, input) // err is a *zodx.Error
//
// Methods that only fit one type, such as Min, belong to the type returned by
// its constructor. The other methods return a plain [Type] and hence end the
// chain of the specific ones.
//
// Checks run in the order of declaration. As in Zod, a refinement of an object
// also runs if members have mere check failures (a bound, a pattern, another
// refinement), and then sees the values of those members as they are at that
// point: a string that was to be transformed is still a string.
//
// For JavaScript inputs, [jsonx.Object.Define] distinguishes an own property
// with value undefined from an absent property during validation.
//
// [Schema] is an interface so that validators from elsewhere, such as plugins,
// can be members or options of the schemas built here.
package zodx
