# libs/pricing behavior specification

Covers `libs/pricing/src/decimal.ts` and `libs/pricing/src/pricing.ts`, corresponding to the Go package `internal/pricing`. `index.ts` only exports symbols.

See the additional vector markers `$repeat` and `$concat` in `docs/spec/libs-json.md`. In `modelPricing.json`, `args` lists entries passed individually. In the results of `collectModelPricingIssues.json`, each issue's `error` takes the form `{"name","message"}`.

In error messages, `<json v>` denotes the text of `JSON.stringify(v)`. Strings are quoted and escaped, NaN becomes `null`, and `undefined` becomes `undefined`. A bigint v instead raises `TypeError` with `Do not know how to serialize a BigInt`.

## libs/pricing/src/decimal.ts

A `DecimalString` represents a decimal number as a string. All arithmetic avoids floating point.

### Constants

| Field | `PUBLIC_LIMITS` | `ARITHMETIC_LIMITS` |
|---|---|---|
| `inputLength` (UTF-16 code units) | 512 | 2048 |
| `significantDigits` | 100 | 1000 |
| `integerDigits` | 400 | 1000 |
| `scale` (fractional digits) | 400 | 1000 |
| `exponent` (absolute value) | 400 | 400 |

| Symbol | Value |
|---|---|
| `DIVISION_SCALE` | 100 |
| `DECIMAL_PATTERN` | `/^([+-]?)(\d+)(?:[.](\d+))?(?:[eE]([+-]?\d+))?$/`, ASCII digits only, no final newline |
| `Decimal` | Independent big.js 7.0.1 constructor with division rounded to 100 decimal places using round half up (ties away from zero) |

### Canonical output

All functions returning `DecimalString` use canonical form. They omit exponents, leading `+`, redundant leading zeros and trailing fractional zeros. Integers have no decimal point. Nonzero magnitudes below 1 start with `0.`. Zero always renders as `0`, including negative zero and negative numbers rounded to zero.

### validateDecimalString(value, label, limits)

Checks run in order.

| Order | Condition | Error |
|---|---|---|
| 1 | Empty string or length exceeds `inputLength` | `TypeError` with `<label> must be a decimal string of at most <inputLength> characters: <json value>` |
| 2 | Does not match `DECIMAL_PATTERN` | `TypeError` with `<label> must be a decimal string: <json value>` |
| 3 | Exponent is outside the safe integer range or its magnitude exceeds `exponent` | `RangeError` with `<label> exponent must be between -<exponent> and <exponent>: <json value>` |
| 4 | Value is zero | Valid, skip remaining checks |
| 5 | Significant digits exceed `significantDigits` | `RangeError` with `<label> must have at most <significantDigits> significant digits: <json value>` |
| 6 | Integer digits exceed `integerDigits` or fractional digits exceed `scale` | `RangeError` with `<label> exceeds the supported <integerDigits>-digit integer or <scale>-digit scale: <json value>` |

Significant digits exclude leading and trailing zeros, including trailing zeros in integers. Step 6 applies the exponent and removes trailing fractional zeros before counting digits, with at least one integer digit. Thus `1e399` is valid, `1e400` is invalid, `10e-400` is valid and `0.1e-400` is invalid.

Returns the original text with any leading `+` removed. `parseDecimal(value, label, limits)` then constructs the exact decimal value.

### Functions

| Function | limits | Behavior |
|---|---|---|
| `parseDecimalString(value, label = 'decimal')` | PUBLIC | Returns canonical form |
| `parseNonNegativeDecimalString(value, label = 'decimal')` | PUBLIC | Non-strings raise `TypeError` with `<label> must be a decimal string: <json value>`. Negative numbers raise `RangeError` with `<label> must be non-negative: <json value>`. `-0` is valid and yields `0` |
| `addDecimalStrings(left, right)` | ARITHMETIC | Exact sum. Uses labels `left decimal` and `right decimal`, checking left first |
| `multiplyDecimalStrings(left, right)` | ARITHMETIC | Exact product with the same labels |
| `divideDecimalString(value, divisor)` | ARITHMETIC | Rounds the quotient to 100 decimal places with ties away from zero. Uses labels `decimal dividend` and `decimal divisor`. A zero divisor (including `-0`) raises `RangeError` with `decimal divisor must not be zero` |
| `decimalStringIsZero(value)` | ARITHMETIC | Tests for zero with label `decimal` |
| `decimalStringToNumber(value)` | ARITHMETIC | Nearest double with label `decimal`. Overflow yields ±Infinity and underflow yields zero. Only negative underflow produces negative zero. Input `-0` yields 0 |

Results may exceed the limits because checks apply only to inputs. Such a result raises an error when passed into a subsequent operation.

## libs/pricing/src/pricing.ts

### Types

| Type | Shape |
|---|---|
| `BillingMetric` | One value from `BILLING_METRICS` |
| `PriceVector` | Partial map from metrics to `DecimalString` in USD per base unit. Missing or `undefined` means unpriced |
| `PricingThresholdOperator` | `gt` or `gte` |
| `PricingThresholdCoordinate` | `{operator, value}` with numeric value |
| `PricingCoordinateValue` | Nonempty string or threshold coordinate |
| `PricingSelector` | Map from axis IDs to coordinates. An empty object denotes Base |
| `PricingContext` | `{serviceTier?: string\|null, inputTokens?: number}` |
| `PricingEntry` | `{selector?, rates}`. Omitting the selector denotes a Base entry |
| `ModelPricing` | `{entries}` |
| `PricedRequest` | `{selector, rates}` with null `rates` when pricing is unavailable |
| `CompiledModelPricing` | `ratesBySelectorKey` and `thresholdBandsByAxisAndEqualityScope` grouped by axis and equality scope |

Each `ModelPricingIssue` variant includes `code` and `error`.

| `code` | Additional fields |
|---|---|
| `empty-catalog` | |
| `empty-rates` | `entryIndex` |
| `invalid-rate` | `entryIndex`, `metric` |
| `invalid-selector` | `entryIndex` |
| `base-count` | `entryIndexes` |
| `rate-metrics` | `entryIndex`, `baseIndex`, `missingMetrics`, `addedMetrics` |
| `duplicate-selector` | `selector`, `selectorKey`, `entryIndexes` |
| `threshold-operator-conflict` | `axisId`, `value`, `entryIndexes` (two elements) |

### Constants

The order of `BILLING_METRICS` determines the output order of all metric lists. The sequence is `input_tokens`, `input_cache_read_tokens`, `input_cache_write_tokens`, `input_cache_write_1h_tokens`, `input_image_tokens`, `input_audio_tokens`, `input_audio_seconds`, `output_tokens`, `output_image_tokens`, `rerank_searches`.

Metrics are disjoint. Each prompt token counts toward exactly one input metric. `input_tokens` and `output_tokens` are general upstream counts that may include non-text tokens. The `_image` metrics cover only usage metered separately upstream. `input_cache_write_tokens` covers general cache writes and corresponds to a five-minute TTL on Anthropic. `input_cache_write_1h_tokens` corresponds to `cache_creation.ephemeral_1h_input_tokens`.

`PRICING_AXES` has the following order.

| `id` | `kind` | `label` | `contextKey` |
|---|---|---|---|
| `serviceTier` | `equality` | `Service Tier` | `serviceTier` |
| `inputTokens` | `threshold` | `Input Tokens` | `inputTokens` |

`axisById` maps IDs to axes.

### Basic functions

| Function | Behavior |
|---|---|
| `billableServiceTier(tier)` | Returns null for null or undefined. Also returns null if trimming and lowercasing yields an empty string, `default` or `standard`. Otherwise returns the original text unchanged |
| `parseBillingMetric(value, label = 'billing metric')` | Returns a known metric string unchanged. Otherwise throws `TypeError` with `<label> is invalid: <json value>`. Matching is case-sensitive without trimming |
| `pricingMetrics(rates)` | Lists known metrics in table order whose rates differ from `undefined`. Ignores unknown keys and counts null as present |
| `validatePriceVector(pricing, path = 'price vector')` | With no metrics, throws `Error` with `<path> must contain at least one rate`. Then uses label `<path>.<metric>` to run `parseNonNegativeDecimalString` in table order. If the result differs from the original, throws `Error` with `<path>.<metric> must be canonical: <json canonical value>` |
| `thresholdMatches(coordinate, value)` | `gt` requires a value above the threshold and `gte` allows equality. NaN always returns false |

`billableServiceTier` uses JavaScript `trim()` whitespace, comprising U+0009 through U+000D, U+0020, U+00A0, U+1680, U+2000 through U+200A, U+2028, U+2029, U+202F, U+205F, U+3000 and U+FEFF. Unlike Go's `strings.TrimSpace`, it includes U+FEFF and excludes U+0085.

### Selector

`canonicalizePricingSelector(selector)` treats undefined and null as empty selectors. Otherwise it processes keys in UTF-16 order by axis ID and returns a new object, so `inputTokens` precedes `serviceTier`. It throws on the first problem.

| Condition | Error |
|---|---|
| Unknown axis | `RangeError` with `unknown pricing selector axis: <id>` |
| Equality value other than a nonempty string, including undefined | `RangeError` with `pricing selector <id> must be a non-empty string` |
| Invalid threshold value | See `canonicalThreshold` with path `pricing selector <id>` |

The function preserves tiers such as `default` and skips trimming.

`canonicalThreshold(value, path)` checks in order. Success returns a new object with keys `operator` and `value` in that order.

| Condition | Error |
|---|---|
| Non-object, null, undefined or Array | `TypeError` with `<path> must be a threshold object` |
| Extra fields | `RangeError` with `<path> has unknown fields: <fields joined with ", " in original order>` |
| Operator other than `gt` or `gte` | `RangeError` with `<path>.operator must be "gt" or "gte"` |
| Value is not a positive safe integer | `RangeError` with `<path>.value must be a positive safe integer` |

`canonicalPricingSelectorKey(selector)` returns compact JSON for the canonical selector, for example `{"inputTokens":{"operator":"gt","value":272000},"serviceTier":"priority"}`. Base yields `{}`.

`parsePricingSelectorKey(key)` performs the inverse operation.

1. Parse with `JSON.parse` and propagate `SyntaxError` unchanged. See `docs/spec/libs-json.md` for messages.
2. For a non-object, null or Array, throw `TypeError` with `pricing selector key must encode an object`.
3. Run `canonicalizePricingSelector`.
4. If reserialization differs from the input in any character, throw `Error` with `pricing selector key is not canonical`. Key order, whitespace, duplicate keys, `1.0`, `1e3` and redundant escapes can all trigger this error.

`selectorCoordinatesByKind(selector, kind)` keeps only axes of the specified kind in their original order. `equalityScopeKey(selector)` is the JSON text of the equality portion, or `{}` if absent.

### collectModelPricingIssues(pricing)

Returns all issues without throwing. With no entries, returns only `empty-catalog` with message `model pricing must declare at least one entry`. Otherwise append issues in the following phases.

1. Visit entries in order and run these checks for each entry.
   - With no metrics, report `empty-rates` with `model pricing entry <i>.rates must contain at least one rate`.
   - For each metric in table order, use label `model pricing entry <i>.rates.<metric>` to run `parseNonNegativeDecimalString`. On failure, use the exception as the `invalid-rate` issue's `error`. If the result differs from the original value, use `Error` with `<label> must be canonical: <json canonical value>`.
   - If selector canonicalization fails, report `invalid-selector` with the original exception as `error`. If canonicalization succeeds but `billableServiceTier(serviceTier)` returns null, use `RangeError` with `pricing selector serviceTier must not denote Base; omit the coordinate instead`.
2. If the number of entries with valid empty selectors differs from one, report `base-count` with those entries in `entryIndexes` and message `model pricing must declare exactly one base entry`.
3. With exactly one Base, compare every other entry's metric set against Base in order, including entries with invalid selectors. For each mismatch report `rate-metrics` with message `model pricing entry <i>.rates must define the same metrics as the base entry (<Base metrics joined with ", ">)`.
4. In order of first appearance, report one `duplicate-selector` per repeated canonical selector. Include all positions in `entryIndexes` and use message `duplicate pricing entry selector: <key>`. Duplicate Base entries also appear here with key `{}`.
5. For `threshold-operator-conflict`, skip invalid selectors and keep only the first occurrence of each canonical selector. Process threshold coordinates in entry order.
   - For an entry without equality coordinates, compare all previously registered scopes in registration order. Otherwise compare only the scope without equality coordinates and then the entry's own scope.
   - If a scope already has the same axis and value with a different operator, report a conflict with `entryIndexes` set to `[registered entry, current entry]` and message `conflicting pricing threshold operators for <axis> at <value> in overlapping equality scopes`.
   - After comparison, overwrite the registration in the current coordinate's own scope even if a conflict occurred.

`validateModelPricing(pricing)` throws the first issue's `error` or returns normally when there are no issues.

### Construction and compilation

| Function | Behavior |
|---|---|
| `compileModelPricing(pricing)` | After validation, maps canonical selector keys to rates and builds threshold lists per axis and scope, deduplicated by value and sorted in descending order. Caches successful results by `pricing` object identity in `compiledPricing` (a weak map). Failures are uncached |
| `pricingEntry(rates, selector?)` | Runs `validatePriceVector` before canonicalizing the selector. Includes `selector` only for a nonempty canonical selector. Preserves the `rates` reference. Allows tiers such as `default` here |
| `modelPricing(...entries)` | Returns `{entries}` and compiles immediately, throwing the first issue's error on invalid input |
| `perMillionTokenRates(publishedRates)` | Divides each value by `1000000` in key order without checking key names or signs. Parse errors use label `decimal dividend` |
| `tokenPricingEntry(publishedRates, selector?)` | Builds an entry from prices per million tokens |
| `tokenBasePricing(publishedRates)` | Builds a Base-only `ModelPricing` from prices per million tokens |

Treat pricing objects as immutable after construction. Changes after compilation do not affect the result. Go can compile at construction or cache by pointer.

### priceRequest(pricing, context)

Pricing may be null. Returns the selected canonical selector and corresponding rates.

1. Compile non-null pricing first, propagating validation errors.
2. Include `context.serviceTier` unchanged in the selector unless null or undefined. An empty string raises `RangeError` with `pricing selector serviceTier must be a non-empty string` even when pricing is null. Callers should apply `billableServiceTier` first.
3. When `context.inputTokens` is defined, combine candidate thresholds from the scope without equality coordinates and the current equality scope. Add the first match in descending value order to the selector. Omit the coordinate if none match.
4. Look up the canonical selector exactly. On a match, return that selector and its rates.
5. On a miss, return Base as `{selector: {}, rates: <Base rates>}`. Skip field-by-field merging, lower thresholds and retries with coordinates removed.
6. For null pricing return `{selector: <canonical selector from step 3>, rates: null}`, which omits `inputTokens`.

Preserve this consequence of steps 3 and 5. If a matching global threshold exceeds all matching thresholds for the current tier and no entry combines that tier and threshold, the request falls back to Base pricing even when the tier has its own price.

Consider entries for Base, `fast`, `fast` with >16, global >100 and `fast` with >200.

| tier | inputTokens | Match |
|---|---|---|
| None | 17 | Base |
| `fast` | 16 | `fast` |
| `fast` | 17 | `fast` with >16 |
| `fast` | 101 | Base |
| `fast` | 201 | `fast` with >200 |

The returned `rates` shares the entry's reference.

## Platform dependencies

Requires exact decimal arithmetic from big.js, `JSON.stringify` and `JSON.parse`, `String.prototype.trim` and `toLowerCase`, and UTF-16 string key ordering. There are no dependencies on other workspace modules. In Go, `internal/jsonx` produces the JSON text.
