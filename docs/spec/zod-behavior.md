# Subset of Zod behavior

This document covers the Zod behavior used by all schemas in `gateway/` and `upstreams/`. The reference versions are `zod@4.6.7` (classic API, English locale), `@hono/zod-validator@0.9.1` and `hono@5.0.3`. A small Go validation package (`internal/zodx`) reproduces this behavior.

Inputs come from JSON bodies, query strings, stored JSON and programmatically constructed values. All schemas use synchronous predicates and transforms exclusively. Asynchronous parsing on HTTP paths produced exactly the same results as synchronous parsing in comparisons performed for every vector during generation.

## Vector format

Vectors live in `internal/zodx/testdata/vectors/`, with one file per construct category. The categories are `string`, `url`, `number`, `scalars` (boolean, null, unknown, never), `literal`, `enum`, `custom`, `array`, `tuple`, `object`, `optionality`, `record`, `union`, `discriminatedUnion`, `refine`, `superRefine`, `transform`, `pipe`, `preprocess`, `httpEnvelope` and `parse`.

For the first 19 categories, `args` is `[schema description, input]` and `result` takes one of these forms.

```json
{"success": true, "data": "..."}
{"success": false, "issues": [], "errorMessage": "indented JSON text of issues"}
```

Key order in `issues` and the text of `errorMessage` must match byte for byte. `parse` uses the same shape except that `result` contains the output value directly on success. Failure records `error`, where `nameProperty` is the error object's `name`.

### Schema descriptions

A description is a JSON object. A type name alone can use string shorthand, so `"string"` equals `{"type":"string"}`. The `error` field sets a custom schema-level message. Apply `checks` to the schema in order.

| `type` | Additional fields | Equivalent syntax |
|---|---|---|
| `string`, `number`, `boolean`, `null`, `unknown`, `never` | `error` | `z.string()`, etc. |
| `url` | `protocol` (regex source) | `z.url({ protocol })` |
| `literal` | `value`, `error` | `z.literal(value)` |
| `enum` | `values`, `error` | `z.enum(values)` |
| `custom` | `fn`, `message` | `z.custom(fn, message)` |
| `array` | `element`, `error` | `z.array(element)` |
| `tuple` | `items` | `z.tuple(items)` |
| `object` | `shape`, `unknownKeys` (omitted, `strict` or `loose`), `extend`, `omit`, `error` | `z.object(shape)` followed by unknownKeys, extend and omit in order |
| `record` | `key`, `value` | `z.record(key, value)` |
| `union` | `options`, `error` | `z.union(options)` |
| `or` | `left`, `right` | `left.or(right)` |
| `discriminatedUnion` | `discriminator`, `options` | `z.discriminatedUnion(...)` |
| `nullable`, `nullish`, `optional`, `exactOptional` | `inner` | `inner.nullable()`, etc. |
| `default` | `inner`, `value` | `inner.default(value)` |
| `pipe` | `in`, `out` | `in.pipe(out)` |
| `preprocess` | `fn`, `inner` | `z.preprocess(fn, inner)` |

| `check` | Additional fields | Description |
|---|---|---|
| `min`, `max` | `value`, `message` or `error` | Length for strings and arrays, numeric value for numbers |
| `nonempty` | | Array length of at least 1 |
| `regex` | `source`, `flags`, `message` | |
| `trim` | | Rewrites the value |
| `int`, `positive`, `nonnegative`, `multipleOf`, `finite` | `value` (multipleOf only), `error` | |
| `refine` | `fn`, `message` or `error`, `path` | |
| `superRefine` | `via` (`addIssue` by default or `push`), `issues` (each with `message` and optional `path`) | Adds all listed issues unconditionally |
| `transform` | `fn` | |
| `transformFail` | `via`, `issue` | Adds one `custom` issue and returns `z.NEVER` |

Named functions

| predicate | Result |
|---|---|
| `fail`, `pass` | Always false and always true, respectively |
| `defined` | Value differs from undefined |
| `notBlank` | Nonempty after `trim` |
| `unique` | Array elements are distinct under SameValueZero |
| `endAfterStart` | `value.end > value.start` using JavaScript comparison rules |
| `isNumber` | `typeof` yields number |

| transform | Result |
|---|---|
| `trim` | JavaScript `trim` |
| `trimToNull` | Returns null for null, undefined or blank text after trimming. Otherwise returns trimmed text |
| `number` | JavaScript `Number(value)` |
| `numberUnlessUndefined` | Preserves undefined and applies `number` to other values |
| `unique` | Removes duplicates, retaining first occurrences |
| `compactList` | Wraps a string in a single-element array, then removes empty strings |
| `tag` | Returns `{ "tagged": value }` |

### HTTP scenarios

Each `httpEnvelope` item contains `mode`, `target`, `schema`, `request` and `response`. When `target` is `json`, `request` has shape `{contentType, body}` and null `contentType` omits the header. For `query`, `request` has shape `{query}`. `response.body` contains the raw response text. The test app returns `{"valid": validated data}` on success and `{"onError": {name, status, message}}` when it catches an exception. These two wrappers are specific to the test app.

## Execution model

A parse maintains `(value, issues)`. Alongside its public fields, each issue has an internal `continue` flag that can be true, false or unset.

Each schema runs as follows.

1. Parse the type. This may add issues or rewrite the value.
2. Set `aborted` if any existing issue has a `continue` flag other than true.
3. Run checks in declaration order.
   - Length checks (`min`, `max` and `nonempty` for strings and arrays) ignore `aborted`. They run whenever no issue has `continue` explicitly set to false and the current value is neither null nor undefined and has a `length` property.
   - Skip other checks when `aborted` is true.
   - After each check, update `aborted` using only the issues it added. Once true, it stays true.

Each schema runs with its own `(value, issues)`. The parent then merges child issues into its list, so child `continue` flags affect the parent's `aborted` state.

| Issue source | `continue` |
|---|---|
| Type errors (`invalid_type`, `invalid_value`, `invalid_union`, `invalid_key`, tuple length errors) | Unset |
| `int` on a non-integer | false |
| `int` on an unsafe integer, `min`, `max`, `positive`, `nonnegative`, `multipleOf`, `regex` and URL format | true |
| `refine` | true |
| `z.custom` | false |
| `superRefine` using `ctx.addIssue` | true |
| `superRefine` or `transform` using `ctx.issues.push` | Unset |
| `transform` using `ctx.addIssue` | Unset |
| `unrecognized_keys` | true |

Implementations must reproduce these consequences.

- After a type error, `regex`, numeric bounds and `refine` stop running, but length checks still inspect values with a length. For `z.string().min(1)` with `[]`, two issues appear in order, `expected string, received array` followed by `expected array to have >=1 items`. The same applies to `z.array(...).min(1)` with `""`.
- All failed bounds, `regex` and `refine` checks appear in declaration order.
- If all child issues allow continuation, the parent object's `refine` and `superRefine` run normally. The parent sees current child values, including original inputs for fields whose `transform` never ran. For example, if `start` and `end` both use a regex followed by numeric conversion, `{start:"x",end:"1"}` first produces a format error for `start` and then the cross-field issue `end must be later than start`.
- A strict object with only unknown-key errors still runs its own refinements on the output with unknown keys removed.
- When `superRefine` adds an issue through `ctx.issues.push`, subsequent `refine` checks on the same schema and parent refinements stop. With `ctx.addIssue`, both continue.

## Final issue format

Remove the internal fields (`inst`, `schema`, `continue` and `input`) from each output issue. Preserve insertion order for the remaining fields and complete the issue as follows.

- If `path` is absent, append `path: []`. Each parent prepends its field name or numeric array index to `path`.
- If `message` is absent, append `message`. A caller-supplied `message` retains its original position.

Thus `refine` uses key order `code, path, message`, `ctx.addIssue({code, message})` uses `code, message, path`, and `ctx.addIssue({code, message, path})` preserves the supplied order. A `path` element can be an empty string.

### Message sources

Use the first available value in this order.

1. The issue's own nonempty `message`.
2. The custom message of the check or schema that produced the issue. The `message` and `error` parameters are equivalent, and a string can also be passed directly.
3. The custom message of the schema containing the check.
4. The default English message.
5. `Invalid input`.

Rule 3 means a schema-level `error` also overrides checks without their own messages. For example, `z.string({error:"msg"}).min(1).regex(/^z/)` given `""` produces two `msg` messages. For a strict object with `error`, unknown keys use that `error` in place of `Unrecognized key`. An object's `error` leaves child fields unaffected.

### Key order and default messages

| Case | Keys in order, excluding trailing `path` and `message` | Default message |
|---|---|---|
| Type error for string, boolean, array, object, record, null or never | `expected, code` | `Invalid input: expected E, received R` |
| Tuple type error | `expected, code` | Same as above with E = `tuple` |
| Number type error | `expected, code`, appending `received` for NaN or ±Infinity (`"NaN"`, `"Infinity"`, `"-Infinity"`) | Same as above |
| Non-object discriminated union input | `code, expected` | Same as above with E = `object` |
| Missing required object key whose child schema accepts undefined | `code, expected` | E = `nonoptional`, R = `undefined` |
| Non-integer | `expected, format, code` with values `int`, `safeint`, `invalid_type` | `Invalid input: expected int, received number` |
| Integer above safe range | `code, maximum, note, origin, inclusive` | `Too big: expected int to be <=9007199254740991` |
| Integer below safe range | `code, minimum, note, origin, inclusive` | `Too small: expected int to be >=-9007199254740991` |
| Numeric upper bound | `origin, code, maximum, inclusive` | `Too big: expected number to be <=N`, using `<N` for an exclusive bound |
| Numeric lower bound | `origin, code, minimum, inclusive` | `Too small: expected number to be >=N`, with `positive` using `>0` |
| Non-multiple | `origin, code, divisor` | `Invalid number: must be a multiple of N` |
| String length | `origin, code, minimum or maximum, inclusive` | `Too small: expected string to have >=N characters`, `Too big: expected string to have <=N characters` |
| Array length | Same as above with `origin` set to `array` | Unit is `items` |
| Tuple length | `code, minimum or maximum, inclusive, origin` | Same as array length |
| regex | `origin, code, format, pattern` | `Invalid string: must match pattern P` |
| URL | `code, format`, sometimes followed by `note` | `Invalid URL` |
| Literal, enum | `code, values` | One value gives `Invalid input: expected V`. Multiple values give `Invalid option: expected one of V1\|V2` |
| Unknown keys | `code, keys` | One key gives `Unrecognized key: "k"`. Multiple keys give `Unrecognized keys: "a", "b"` |
| Invalid record key | `code, origin, issues` | `Invalid key in record` |
| union | `code, errors` | `Invalid input` |
| Discriminator mismatch | `code, errors, note, discriminator, options, path` | `Invalid discriminator value. Expected 'a' \| 'b'` |
| `refine`, `custom` | `code` | `Invalid input` |

Each `\|` in the table represents a single vertical bar in the message. The following rules also apply.

- Possible `code` values are `invalid_type`, `invalid_value`, `invalid_format`, `too_big`, `too_small`, `not_multiple_of`, `unrecognized_keys`, `invalid_key`, `invalid_union` and `custom`.
- The `note` text is `Integers must be within the safe integer range.` for safe integers, `No matching discriminator` for discriminators and `Invalid URL format` for URLs.
- Messages enclose string values in double quotes without escaping them. Keys containing quotes can produce text such as `"q""`. Numbers and booleans use JavaScript text representations.
- `R` can be `undefined`, `null`, `boolean`, `string`, `number`, `array` or `object`. NaN and infinities render as `NaN`, `Infinity` and `-Infinity`. This applies to every `expected` type. For example, a string schema given NaN reports `received NaN`.
- `P` and the `pattern` field use the regex's `toString` text. Delimit the source with `/`, append flags and render each unescaped `/` in the source as `\/`.
- Safe range checks for `int` use `origin: "int"`. Ordinary bounds use `origin: "number"`.

### Error object

`ZodError.message` contains the `JSON.stringify` text of the issues array with two-space indentation. An empty array yields `[]`. The `name` is `ZodError`. Since `issues` is non-enumerable, direct JSON serialization of the error object includes only `name` and `message`.

## Construct semantics

### string

Accepts strings only. Length counts Unicode code points. Each surrogate pair, lone surrogate and individual combining character counts as one. Other project modules count UTF-16 code units.

- `trim` rewrites the value using JavaScript whitespace rules. Later checks see the rewritten value. It removes U+00A0 and U+FEFF and retains U+0085. `min(1).trim()` accepts `" "` and outputs `""`.
- `regex` searches the entire value using JavaScript semantics. Without the `$` anchor's multiline mode (the `m` flag), it matches only at the end, so `"a\n"` fails to match `^[a-z]+$`.
- Neither string nor number schemas coerce inputs.

### url (plugin manifest `homepage` only)

The protocol regex is `/^https?$/`. Trim the input first, then proceed as follows.

1. Require the trimmed text to start with `http://` or `https://`, case-insensitively. Failure includes a `note`.
2. Require the WHATWG URL parser to accept the text. Failure omits the `note`.
3. On success, return the trimmed text with tab, LF and CR removed. Preserve case and any trailing slash.

### number

Rejects NaN, ±Infinity and all non-number values. Accepts `-0` unchanged. `finite` imposes no additional restriction.

`multipleOf(step)` compares `ratio = value / step` with the nearest integer. The value counts as a multiple if the absolute difference is less than `4 × 2^-52 × max(|ratio|, 1)`, using JavaScript `Math.round` for rounding. Consequently, very large values always pass this check.

### boolean, null, unknown, never, literal, enum

- Literal and enum use SameValueZero comparison. Literal `0` accepts `-0` unchanged.
- Default enum messages list options in declaration order. A single-option enum uses the literal message format.
- `never` rejects every value. This project always wraps it in `exactOptional` to reject a key whenever present.

### custom

A falsy predicate result fails. Failure sets `continue` to false, skipping subsequent checks.

### array and tuple

Arrays parse each element into a new array. Element issues appear in index order, followed by issues from the array's own checks.

A two-item tuple with too few items reports only one `too_small` and skips element parsing. With too many items it reports `too_big` first, followed by issues for the first two elements. Extra elements are never parsed.

### object

Input must be a non-null object other than an array. `error` overrides only the object's own issues.

1. Parse fields in shape declaration order.
2. Process unknown keys in input key order. The default discards them. Strict mode collects them into one `unrecognized_keys` after field issues. Loose mode (`looseObject`, `.loose()`, `.passthrough()`) copies them unchanged.

The new output object starts with known fields in shape order, followed in loose mode by unknown fields in input order. JavaScript's integer-keys-first rule then applies.

- The key `__proto__` never enters the output. Strict mode reports it as unknown and loose mode silently discards it.
- Names such as `constructor` and `toString` behave as ordinary keys.
- `extend` overrides fields of the same name while retaining strictness. `omit` removes fields while retaining strictness, making the removed keys unknown. Overridden fields retain their positions and new fields appear at the end.

### Missing keys, undefined and null

JSON inputs cannot contain undefined properties, but programmatically constructed values can.

| Field schema | Missing key | Value is undefined | Value is null |
|---|---|---|---|
| Required `string` and similar fields | `expected string, received undefined` | Same as missing | Type error |
| Required `unknown` | `expected nonoptional, received undefined` | Accepted, key retained | Accepted |
| `exactOptional(X)` | Accepted, key omitted | Apply X, usually fails | Apply X |
| `optional(X)` | Accepted, key omitted | Accepted, key retained with undefined | Apply X |
| `nullable(X)` | Treat as required | Apply X | Accepted |
| `nullish(X)` | Accepted, key omitted | Accepted, key retained with undefined | Accepted |
| `default(X, d)` | Output `d` | Output `d` | Apply X |

- For a missing `exactOptional` key, discard inner schema issues and transform results. Absence succeeds even when the inner schema has a failing transform.
- A `default` value bypasses X validation and any transform in X.
- When a transform follows `nullish`, as for `site_name`, a missing key runs the transform with undefined and writes its result to the output. The key is always present in the output.
- When `exactOptional` wraps a union followed by a transform and then a pipe, a missing key stays absent from the output.

Required `z.unknown()` fields include `upstreamRecordEnvelope`'s `config` and `state`, a dump frame's `event`, and imported records' `name` and `labels`. Missing fields use the `nonoptional` message above.

### record

Requires a plain object. On error, `expected` is `record`. Process keys in input order.

1. Skip `__proto__`.
2. Validate the key with the key schema. On failure add `invalid_key` with `path` pointing to the key and `issues` containing the key schema's complete issue list. Skip the corresponding value.
3. Validate the value and prepend the key name to each issue's `path`.

### union

Try options in order and return immediately on the first option without issues. If all fail, apply these rules.

- If exactly one option has not aborted (all its issues have `continue: true`), return its issues directly without wrapping.
- Otherwise return one `invalid_union` with `errors` listing each option's full issue array in option order. Each `path` is relative to the union value.

Thus the retention union given `1` returns both `too_small` and `not_multiple_of`, while `1.5` yields `Invalid input`. Among two strict object options, an option with only unknown-key issues also counts as having continued.

### discriminatedUnion

Non-object input produces a type error. Otherwise select by discriminator value and return only that option's result. For an unmatched value or missing key, the issue's `path` points to the discriminator field and `options` lists values in declaration order, expanding enum discriminators into their individual values.

### refine and superRefine

Append the `refine` check's `path` argument to the current location. Both checks preserve the value. `superRefine` can add multiple issues at once, emitted in insertion order.

### transform, pipe and preprocess

`schema.transform(f)` is equivalent to piping into a transform schema. If any issue on the left has a `code` other than `unrecognized_keys`, skip the right side and return the left side's issues and value unchanged. With only unknown-key issues on the left, the right side still runs but the overall result remains a failure.

Adding an issue inside a transform and returning `z.NEVER` signals failure. The issue's `path` is the current location. Exceptions thrown by transforms propagate through parsing. This project's transforms catch expected exceptions themselves.

`preprocess(f, X)` runs f before validating with X. When wrapped in `exactOptional`, a missing key discards the result. The dump list's `limit` uses `Number(value)`. An empty string becomes 0, repeated parameters become NaN, `"0x10"` becomes 16 and surrounding whitespace is ignored.

### Raw numbers

The data plane parses bodies with a parser that preserves source text. Numbers that cannot round-trip exactly through float64 become raw numbers. Zod sees each as an object whose only key is `rawJSON`.

- `string`, `number`, `boolean` and `array` report `received object`.
- Loose objects and records accept the value and output `{"rawJSON": "original text"}`.
- `unknown` and custom predicates receive the original value. This lets alpha search's `max_results` accept exact integer tokens.

Control plane bodies use standard `JSON.parse`, producing only float64 for numbers.

## HTTP envelope

### Input extraction

For the `json` target, follow these steps.

1. If `Content-Type` still contains a comma after removing double-quoted strings, throw 400 `Invalid Content-Type`.
2. Trim and lowercase the portion before the first semicolon and match it against `/^application\/([\w.-]+\+)?json$/i`. If the header is missing or fails to match, validate `{}` without reading the body.
3. On a match, parse the body. An empty body or invalid JSON raises 400 `Malformed JSON in request body`. The last occurrence of a duplicate key wins.

Both exceptions are `HTTPException` instances handled by the app's `onError`. The control plane's `onError` converts them to `{"error": message}` with the corresponding status code.

For the `query` target, a parameter appearing once is a string and repeated parameters form a string array. Decode `+` as a space. A bare key has value `""`. Preserve invalid percent encodings such as `%zz` and `%ff` verbatim.

### Failure responses

| Call site | Status | Body |
|---|---|---|
| Gateway runtime `zValidator` (all control plane routes, dump routes, plugin routes and upstream action routes) | 400 | `{"error": first issue's message}` |
| agent-setup `/` (POST, PUT) and `/heartbeat` | 400 | `{"success": false, "error": {"name": "ZodError", "message": indented JSON text of issues}}` |
| alpha search | 400 | First issue's message in an OpenAI error body |

The first envelope uses only the first issue, so issue order directly determines the text clients see. `Content-Type` is `application/json`.

Other manual call sites for upstream creation, data import, plugin manifests and archive checks use only the first issue's message. Dumps, SDK meta and storage reads use the `ZodError`-throwing `parse` method. Each module's specification describes its surrounding text.

## Usage inventory

| Construct | Example uses |
|---|---|
| `string` with `min`, `max`, `regex`, `trim`, `refine` | IDs, names, usernames, API keys, archive paths |
| `number` with `int`, `positive`, `nonnegative`, `min`, `max`, `multipleOf`, `finite`, `refine` | IDs, hue, ordering, retention, import counts |
| `literal` (string, number, true) | Discriminators, version numbers, `adaptive: true` |
| `enum`, `union`, `or`, `discriminatedUnion` | Choices, sets of allowed numbers, access scopes |
| `object` (default, strict, loose), `extend`, `omit` | All bodies and stored records |
| `record` | alias rules, pricing selector, path overrides, symbol hash |
| `exactOptional`, `nullable`, `nullish`, `optional`, `default` | PATCH fields, clearable fields, legacy stored records, import defaults |
| `never({error}).exactOptional()` | Rejecting `sort_order` |
| `unknown().transform` and `z.NEVER` | Validating with an existing parser and converting exception messages to issues |
| `custom` | Metrics buckets, raw integers, object checks that include arrays during import |
| `preprocess`, `pipe` | Numeric query parameters and multivalue filters |
| `url` | plugin `homepage` |
| `array().nonempty()`, `tuple` | model prefix, headers |

Required JavaScript behavior includes own-property enumeration order, `JSON.stringify` indentation, Number/string conversions, RegExp semantics and `toString`, WHATWG URL parsing and the whitespace set used by string `trim`.
