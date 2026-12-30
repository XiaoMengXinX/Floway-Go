# libs/json behavior specification

Covers `libs/json/shared` (`base-encoding.ts`, `json.ts`, `json-encode.ts`, `lazy-text.ts`) and `libs/json/runtime` (`lazy-json.ts` and streaming parsing), corresponding to the Go package `internal/jsonx`.

Unless otherwise stated, string lengths, indices and slices use UTF-16 code units, and byte lengths use UTF-8. WS denotes JSON whitespace (U+0020, U+0009, U+000A and U+000D).

Contents — [Golden vector format](#golden-vector-format), [Value model](#value-model), [json.ts](#libsjsonsharedsrcjsonts), [json-encode.ts](#libsjsonsharedsrcjson-encodets), [base-encoding.ts](#libsjsonsharedsrcbase-encodingts), [lazy-text.ts](#libsjsonsharedsrclazy-textts), [lazy-json.ts](#libsjsonruntimesrclazy-jsonts), [Streaming JSON parser](#streaming-json-parser), [Platform dependencies](#platform-dependencies)

## Golden vector format

This module extends the marker objects in `docs/spec/README.md` with the following markers. They can nest anywhere in `args`, `result` or `store`.

| Marker | Meaning |
|---|---|
| `{"$lazyText":[chunk…]}` | Normalized `LazyText` with chunks of the form `{"kind":"inline","text"}` or `{"kind":"blob","blob":{…}}` |
| `{"$repeat":[s,n]}` | String `s` repeated `n` times |
| `{"$concat":[…]}` | Concatenate strings in order (elements may be marker objects) |
| `{"$object":[[k,v]…]}` | Object built in order, with marker objects allowed as keys |
| `{"$pattern":{"length","mul","add"}}` | Bytes with byte i equal to `(i*mul+add) & 255` |
| `{"$utf8":s}` | UTF-8 bytes of string `s` |
| `{"$sha256","byteLength"}` | Digest for byte results exceeding 2048 bytes |

For a result written as `{"$json":text}`, serialize the actual return value and compare it byte for byte with `text` to check both key order and original number text. In `parseJSONWithRawNumbers`, cases beginning with `number kind` record the return value directly. An ordinary JSON number denotes a double and `$rawNumber` preserves the original text. For cases named `deep …`, the result is the byte count after parsing and reserializing.

Chunked results have the form `{"chunkLengths":[…], …}`. The remaining fields give `$bytes` or a digest (`$sha256` and `byteLength`) of all chunks concatenated. The contract covers the concatenated content. See individual functions for chunk boundaries.

Unspill vectors (`unspillLazyText`, `unspillAllLazyText` and `unspillLazyFields`) have additional fields.

| Field | Meaning |
|---|---|
| `blobs` | Store contents mapping keys to bytes. `null` means no store supplied |
| `gets` | Store `get` calls in invocation order |
| `sameIdentity` | Whether the return value and input share the same reference |
| `matchCalls` | For `unspillLazyFields` only, the sequence of keys passed to `match` |

The second argument to `unspillLazyFields`, `{"rules":[[type,key]…]}`, describes `match`. It returns true if any rule has a matching key and its `type` is null or equal to `parent.type`.

`jsonReplayableBody` uses scenario vectors.

| Field | Meaning |
|---|---|
| `store` | Maps keys to `{chunks, open?, failAfter?}`. `null` omits the store. The stream emits `chunks` in order and ends normally unless `failAfter` supplies an error message to raise afterward |
| `store[k].open` | By default the stream is immediately available. `"null"` yields null. `"reject"` fails asynchronously with `open failed <key>`. `"throw"` throws synchronously with `open threw <key>`. `"late"` waits for a `resolve:<key>` step |
| `steps` | `read` reads one chunk. `drain` reads to completion or error. `cancel` cancels. `resolve:<key>` makes a late stream ready |
| `error` | Construction error, in which case `result` is absent |
| `contentLength`, `openedBeforeRead` | Declared length and keys already opened after `open()` but before the first read |
| `result[i]` | The step's `chunk`, `done` or `error` (including `cause`), plus cumulative `opened` (in opening order) and `cancelled` (sorted) after the step settles |

## Value model

### Types

| Type | Definition |
|---|---|
| `JsonObject` | Map from string keys to arbitrary values |
| `RawJsonValue` | An intrinsic raw scalar with read-only `rawJSON` source text. Objects, arrays and surrounding whitespace are invalid |
| `RawJsonNumber` | Immutable number token whose sole field `rawJSON` contains the original text. Created by the JavaScript intrinsic `JSON.rawJSON`. A plain object `{rawJSON:"…"}` cannot impersonate it |
| `MaybeRaw<number>` | Double or `RawJsonNumber` |
| `ExternalBlobRef` | See the next table |
| `LazyTextChunk` | `{kind:"inline", text}` or `{kind:"blob", blob}` |
| `LazyText` | Immutable rope with private instance identity and a `chunks` field |
| `TextValue` | `string` or `LazyText` |
| `LazyTextBlobStore` | `get` and `getStream` accept a key and an optional byte range (offset, length), returning bytes or a stream respectively, or null for a missing key |
| `InlineDataUrlMatch` | `{header, mimeType, rest}` with `rest` of the same kind as the input |
| `UnspilledText<T>` | Type-level only. Replaces occurrences in `T` of `LazyText` with string |
| `ReplayableBody` | From `libs/http`, with `contentLength` and `open()` |

Fields of `ExternalBlobRef`

| Field | Type | Meaning |
|---|---|---|
| `fileKey` | string | Key in the store |
| `encoding` | `"utf8"` or `"base64-binary"` | Store the text's UTF-8 bytes directly, or store raw binary whose standard padded Base64 representation is the text |
| `rawByteLength` | number | Number of stored bytes |
| `textByteLength` | number | UTF-8 byte count of the text. For `base64-binary` this is `ceil(raw/3)*4` |
| `jsonEscapedByteLength` | number | UTF-8 byte count after JSON escaping, excluding surrounding quotes |
| `textHash` | Optional string | Identifies the logical text for consumers that need it. Reading bytes preserves this value |

### Object key order

Enumerate array index keys first in ascending numeric order, then all other string keys in order of first insertion.

- An array index key is the canonical decimal text of an integer from 0 through 4294967294 (2^32−2). `"01"`, `"+1"`, `"-1"`, `"1.5"`, `"1e3"`, `" 1"`, `""`, `"4294967295"` and larger numbers are ordinary string keys.
- Classify keys after decoding escapes, so `"\u0031"` is `"1"`.
- Keys equal after decoding are duplicates. The last value wins, the first position remains and nested objects do not merge.
- Reassigning a key preserves its position. Deleting and reinserting a string key moves it to the end of the string keys.
- `__proto__`, `constructor`, `toString` and `hasOwnProperty` are ordinary keys in parsed results. See `cloneJsonValue` for its exception involving `__proto__`.

### Number to string

Ordinary doubles follow ECMAScript Number::toString (radix 10). Choose the shortest significant digit sequence that uniquely round-trips to the double. Among candidates of equal length choose the closest to the exact value. Let d be the digit sequence of length k with value 0.d × 10^n.

| Condition | Output |
|---|---|
| ±0 | `0` |
| k ≤ n ≤ 21 | d followed by n−k copies of `0` |
| 0 < n ≤ 21 and n < k | Insert a decimal point after digit n |
| −6 < n ≤ 0 | `0.` followed by −n copies of `0` and then d |
| Otherwise, k = 1 | `d`, `e`, exponent sign, `abs(n−1)` |
| Otherwise, k > 1 | `d1.d2…`, `e`, exponent sign, `abs(n−1)` |

The exponent sign is always `+` or `-`, without zero padding on the exponent. Examples include `1e+21`, `100000000000000000000`, `0.000001`, `1e-7` and `5e-324`. Nonfinite values in `jsonNumberText` render as `NaN`, `Infinity` and `-Infinity`. JSON encoding renders them as `null`.

### String

Strings may contain lone surrogates. JSON output uses these escapes.

| Code unit | Output |
|---|---|
| U+0022, U+005C | `\"`, `\\` |
| U+0008, U+0009, U+000A, U+000C, U+000D | `\b`, `\t`, `\n`, `\f`, `\r` |
| Remaining U+0000 through U+001F | `\u00xx` in lowercase hex |
| Unpaired surrogate | `\udxxx` in lowercase hex |
| Everything else, including `/`, U+007F, U+2028, U+2029, U+FEFF, `<`, `>` and `&` | Unchanged UTF-8 |

Adjacent high and low surrogates always form one character, whether they come from escapes, literals or concatenation. Concatenating WTF-8 strings must therefore merge surrogate pairs across the boundary into the four-byte form.

## libs/json/shared/src/json.ts

### Constants and local helpers

| Symbol | Behavior |
|---|---|
| `jsonWithRawNumbers` | Typed view of the platform `JSON` object exposing `rawJSON` and `isRawJSON` |
| `isJsonNumberToken(text)` | True if the first character is `-` or an ASCII digit. Used only on validated JSON scalar tokens |
| `describeInvalidJsonNumber(value)` | Formats values for errors. Raw numbers use their original text. Other non-null objects use tags such as `[object Array]`, `[object Object]` and `[object Uint8Array]`. Everything else uses `String(value)`, yielding `null`, `undefined`, `true`, unquoted strings, doubles formatted as above (−0 becomes `0`) and decimal bigints |
| `numberTokenNeedsRaw(source, value)` | For ±0, true unless the source is `0`. Otherwise true for nonfinite values or when `String(value)` differs from the source |
| `isExactIntegerJsonToken(source)` | See below |
| `hasRawNumberToken(text)` | Performance precheck only. See `parseJSONWithRawNumbers` |

`isExactIntegerJsonToken` determines whether a valid number token is mathematically integral without floating-point conversion of the significand. An all-zero significand returns true. Otherwise let f count fractional digits, z count trailing zeros in the significand and e denote the exponent. The result is `e − f + z ≥ 0`. The exponent is read as a double. The comparison remains valid when extreme exponents become ±Infinity.

### Number functions

| Function | Behavior |
|---|---|
| `parseJsonNumberToken(source)` | Convert with JS Number. Return `rawJsonNumber(source)` when `numberTokenNeedsRaw` holds, otherwise return the number regardless of safe integer bounds |
| `rawJsonNumber(text)` | Converts the argument to a string and requires exactly one JSON scalar token without surrounding WS. A number returns a raw number preserving its text even when a double represents it exactly (for example `1`). See errors below |
| `isRawJson(value)` | True only for intrinsic raw tokens, including strings, booleans and null. False when the platform lacks the intrinsic check |
| `isRawNumber(value)` | True for an intrinsic raw value whose token is a number. Other raw values such as `true` return false |
| `isJsonNumber(value)` | Double (including NaN and Infinity) or raw number |
| `jsonNumberText(value)` | Original text for raw values, otherwise `String(value)`. Negative zero yields `0` |
| `readFiniteJsonNumber(value)` | Returns finite doubles unchanged (preserving −0) and raw numbers converted to doubles if finite. `-0` yields −0 and `1e-400` yields 0. All other cases yield `undefined` |
| `readSafeJsonInteger(value)` | Requires a safe integer double. For raw numbers, the converted double must be a safe integer and `isExactIntegerJsonToken` must be true. Normalizes −0 to 0. Otherwise returns `undefined` |
| `requireFiniteJsonNumber(value, label)` | Like `readFiniteJsonNumber`, but on `undefined` throws `RangeError` with `<label> must be a finite number: <desc>` |
| `requireSafeJsonInteger(value, label)` | Like `readSafeJsonInteger`, throwing `RangeError` with `<label> must be a safe integer: <desc>` on failure |
| `requireNonNegativeSafeJsonInteger(value, label)` | Also requires ≥0. Throws `RangeError` with `<label> must be a non-negative safe integer: <desc>` on failure |
| `parseJsonNumber(value, field)` | Returns finite input unchanged (preserving raw values and −0). Otherwise throws `Error` with `<field> must be a finite number` |
| `jsonInteger(bigint)` | Returns a double if the decimal text matches the double's `String` representation, otherwise a raw number. Examples include 2^53 as double, 2^53+1 as raw, 10^20 as double and 10^21 as raw |

A safe integer has absolute value ≤9007199254740991. Numeric strings never count as numbers.

All `rawJsonNumber` errors are `SyntaxError` instances. Check in table order.

| Input | Message |
|---|---|
| Empty string | `Invalid value for JSON.rawJSON` |
| First character is WS, `{` or `[` | Use the `Unexpected token` message in the next section |
| Invalid initial scalar token | Same message as `parseJSONWithRawNumbers` |
| Any character after a valid scalar, including WS | `Invalid value for JSON.rawJSON` |
| Valid string, `true`, `false` or `null` | `Expected a JSON number token, got <original text>` |

### parseJSONWithRawNumbers(text)

Implements strict ECMAScript `JSON.parse` with number text preservation. Each number token becomes a raw number if `numberTokenNeedsRaw` is true and a double otherwise. Reserializing the parsed result therefore reproduces every number token verbatim.

| Retained as double | Retained as raw |
|---|---|
| `0`, `-1`, `1.5`, `0.000001`, `1e-7`, `1e+21`, `5e-324`, `9007199254740992`, `100000000000000000000` | `-0`, `0.0`, `0e0`, `1.0`, `1e2`, `1E-7`, `1e21`, `0.0000001`, `9007199254740993`, `1e999`, `1e-400` |

The implementation strategy lies outside the contract. The reference uses `hasRawNumberToken` to scan tokens outside strings and calls `JSON.parse` directly if none look suspicious. Indicators are an exponent, negative zero, trailing fractional zeros, at least six zeros after `0.` followed by a nonzero digit, or at least 16 digits overall. The precheck produces results equivalent to checking each token individually.

Any value is valid at the top level. Only the four WS characters count as whitespace. A BOM, U+00A0, U+000B or U+000C is an error. Trailing commas, comments and leading `+` are forbidden. Strings reject literal U+0000 through U+001F. A `\u` requires four hex digits of either case. Only `"\/bfnrtu` are valid escapes. Lone surrogates survive both escaped and literal input.

Without raw numbers, only available memory limits nesting depth. With raw numbers, the reference exhausts the stack and throws `RangeError` (`Maximum call stack size exceeded`) somewhere between 1000 and 3000 levels depending on the runtime. Go need not reproduce that threshold.

#### Error messages

Report the first error as a `SyntaxError`. `<at p>` stands for ` in JSON at position <p> (line <l> column <c>)`, where p is a zero-based UTF-16 offset. Lines and columns start at 1. Each of `\n`, `\r` and `\r\n` counts as one line break. At end of input p equals the text length.

| Case | Message |
|---|---|
| End of input where a value is required, incomplete literal prefix (`tru`) or end after a backslash | `Unexpected end of JSON input` |
| Entire input is exactly `undefined`, `NaN`, `Infinity` or `[object Object]` | `"<full input>" is not valid JSON` |
| `{` followed by neither `"` nor `}`, including end of input | `Expected property name or '}'<at p>` |
| Missing `"` after an object comma, including end of input | `Expected double-quoted property name<at p>` |
| Missing `:` after a property name, including end of input | `Expected ':' after property name<at p>` |
| Missing `,` or `}` after a property value, including end of input | `Expected ',' or '}' after property value<at p>` |
| Missing `,` or `]` after an array element, including end of input | `Expected ',' or ']' after array element<at p>` |
| Non-WS character after the top-level value | `Unexpected non-whitespace character after JSON<at p>` |
| Unclosed string | `Unterminated string<at text length>` |
| Control character in a string | `Bad control character in string literal<at p>` |
| Invalid escape character | `Bad escaped character<at character after the backslash>` |
| Non-hex character or end of input after `\u` | `Bad Unicode escape<at first non-hex position>` |
| No digit after `-` | `No number after minus sign<at p>` |
| No digit after the decimal point | `Unterminated fractional number<at p>` |
| Exponent without digits | `Exponent part is missing a number<at p>` |
| Digit after a leading zero, or digit or `-` encountered while matching a literal | `Unexpected number<at p>` |
| `"` encountered while matching a literal | `Unexpected string<at p>` |
| Other unexpected characters, including those encountered while matching a literal | See below |

Unexpected characters produce `Unexpected token '<c>', <context> is not valid JSON`. Since `<c>` is a single UTF-16 code unit, an astral character produces a lone high surrogate. Let n be the input length and p the error position.

| Condition | Context |
|---|---|
| n ≤ 20 | `"<full input>"` |
| n > 20, p < 10 | `"<0 to p+10>"...` |
| n > 20, 10 ≤ p < n−10 | `..."<p−10 to p+10>"...` |
| n > 20, p ≥ n−10 | `..."<p−10 to end>"` |

Ranges include the start and exclude the end. Context text is unescaped.

### parsePartialJSONWithRawNumbers(text)

Extracts the complete portion of an incomplete JSON input. Tokenize loosely, strip the incomplete suffix, add closing tokens, reconstruct the text and pass it to `parseJSONWithRawNumbers`. Propagate errors from the last step unchanged. Positions and context refer to the reconstructed text. The tokenizer and suffix rules derive from the Anthropic TypeScript SDK partial JSON parser (MIT, Copyright 2023 Anthropic, PBC). Retain this license notice when porting.

Token kinds are `brace` (`{`, `}`), `paren` (`[`, `]`), `separator` (`:`), `delimiter` (`,`), `string`, `number` and `name`.

`tokenizePartialJSON(input)` scans from left to right, applying the first matching rule each time.

| Current character | Action |
|---|---|
| `\` | Skip one character |
| `{ } [ ] : ,` | Emit the corresponding token |
| `"` | Find the next `"` preceded by an even number of consecutive backslashes, counting only those inside this string. Use the raw text between quotes without decoding. If no closing quote exists, emit no token and discard all remaining input |
| JavaScript regex `\s`, including U+00A0, U+FEFF, U+2028, U+2029 and Unicode Zs | Skip |
| ASCII digit, `-` or `.` | Consume an optional `-`, then digits, `.`, `e`, `E` and, immediately after `e` or `E`, either `-` or `+`. Mark the token unterminated if scanning reaches the input end. Skip format validation, so `1.5.2`, `-` and `.5` each form one token |
| ASCII letter | Consume consecutive ASCII letters. For exactly `true`, `false` or `null`, emit a `name` token. Otherwise discard the word **and skip one additional character after it**, whatever it is |
| Other | Skip one character |

`stripIncompleteJSONSuffix(tokens)` first finds the innermost unclosed bracket across all tokens. Push openers and pop for any closer regardless of type. Popping an empty stack has no effect. Keep this result fixed while trimming. Then loop from the end.

| Final token | Action |
|---|---|
| `separator` | Remove and continue |
| `number`, unterminated or failing to match `^-?(0\|[1-9][0-9]*)(\.[0-9]+)?([eE][-+]?[0-9]+)?$` | Remove and continue |
| `string` with innermost `{` and previous token `delimiter` or `{` | Treat as a key without a value, remove and continue |
| `delimiter` | Remove and **stop** |
| Other or no tokens left | Stop |

A number ending at the input boundary is always discarded because it may still be incomplete. Closed string values and complete literals at the end survive.

`closeOpenJSONContainers(tokens)` maintains a list of pending closers. An opener appends its corresponding closer. A closing token removes the last matching closer or, if none matches, the last list item. Append the remaining closers in reverse order.

`generateJSONFromTokens(tokens)` joins tokens directly, restoring quotes around strings. Removing all original WS can fuse adjacent tokens. For example, `{"a":1 1.0 ` yields `{"a":11.0}` and `[1e5+1 ` yields `[1e51]`.

| Input | Result |
|---|---|
| Empty string, `123`, `"abc`, `tru` | `Unexpected end of JSON input` |
| `123 `, `true`, `"abc"` | `123`, `true`, `"abc"` |
| `{`, `{"a`, `{"a":`, `{"a":1.5` | `{}` |
| `{"a":1,"b"` | `{"a":1}` |
| `["a","b"` | `["a","b"]` |
| `[1,{"a":[2,3` | `[1,{"a":[2]}]` |
| `[1,,` | Error because only one comma is removed |
| `{"a":nullx}` | `{}` because `}` is skipped along with the word and then restored |

### isJsonObject(value)

True for a non-null object other than an Array, `LazyText` or any `JSON.rawJSON` value. In the reference, `Uint8Array`, `Date` and `Map` also qualify. Functions return false.

### cloneJsonValue(value)

Recursively copies arrays and values that satisfy `isJsonObject`. Other values pass through unchanged, preserving the identity of `LazyText` and raw numbers. Key order, properties with `undefined` values and array holes survive. Each occurrence is copied separately, so shared subtrees become independent. Cycles exhaust the stack (`RangeError`).

The key `__proto__` is absent at every level of the result. Ordinary assignment in the reference invokes the prototype setter. An object value becomes the result's prototype and a primitive value is ignored. In Go, dropping the key suffices to match enumerable properties and serialized output.

## libs/json/shared/src/json-encode.ts

### Constants

| Symbol | Value |
|---|---|
| `textEncoder` | WHATWG UTF-8 encoder |
| `NEEDS_JSON_ESCAPE_PATTERN` | Matches any code unit among `"`, `\`, U+0000 through U+001F and U+D800 through U+DFFF. Used only to skip strings requiring no escaping |
| `LITERAL_FLUSH_CHARS` | 16384 |
| `JSON_STRING_SLICE_CHARS` | 32768 |

### Functions

`jsonEscapedStringUtf8ByteLength(text)` returns the UTF-8 byte length of the escaped string excluding quotes, following the escape table above. A lone surrogate counts as six bytes and a pair as four.

`encodeEscapedSlice(slice)` returns the escaped UTF-8 bytes of a string slice without quotes.

`emitJsonStringContentBytes(value, onBytes)` emits escaped content synchronously through a callback, excluding quotes. An empty string causes no call. Lengths up to 32768 cause one call. Longer strings use slices of 32768 code units, extended by one when needed to preserve a surrogate pair.

`replaceJsonValue(raw, key)` runs before encoding each value.

1. Pass intrinsic raw tokens and `LazyText` through unchanged. For objects and BigInt, read `toJSON` once. Call it when callable, with the original receiver and the root key `""`, decimal array index or original property key. Propagate getter and call errors. Process the result without looking up `toJSON` again.
2. Functions and symbols become `undefined`, including functions with a `toJSON` property.
3. Recognize wrappers by internal primitive slots across realms and subclasses. Number and String use the corresponding coercion. Boolean and BigInt use the internal value. Arrays and plain or null-prototype objects stay intact. A `constructor` field has no effect.

Go uses `ToJSONFunc` for callable object properties and the `ToJSON(string) (Value, error)` method for native adapters. Primitive pointers represent boxed values.

### jsonByteChunks(value)

This lazy generator yields UTF-8 JSON chunks in order. Concatenation matches compact `JSON.stringify` with these exceptions.

`LazyText` yields `{"chunks":[…]}`. Use `jsonReplayableBody` to stream external content as string data.

| Value | Output |
|---|---|
| raw scalar | Original text, including `1e999` and string escapes |
| double | Number to string, with `null` for nonfinite values and `0` for −0 |
| `undefined` in an object | Omit the property |
| `undefined` or a hole in an array | `null` |
| `Uint8Array` | Object keyed by indices, for example `{"0":7,"1":8}` |
| `Map`, `Set` | `{}` |
| bigint | Throws `TypeError` with `Do not know how to serialize a BigInt` |
| Ancestor repeated on the current path | Throws `TypeError` with `Converting circular structure to JSON` |

The same object may recur in different branches. Traversal uses an explicit stack, so call stack depth imposes no limit. Errors arise only when traversal reaches the offending value. Earlier chunks may already have been emitted. Capture object keys on entry and read values as visited.

A text buffer measured in UTF-16 code units determines chunk boundaries.

- For a string key or value of length ≥32768, write the opening quote and flush. Emit one chunk per 32768 code units using the surrogate pair rule above. Write the closing quote into the buffer without checking for a flush.
- For shorter strings, check once after writing the opening quote, content and closing quote. Also check after each number, literal, `{`, `[`, `}` and `]`. Skip checks after commas and colons.
- At each check, flush if buffer length is ≥16384. Flush the remainder when traversal ends. Never emit empty chunks.

For example, `{s: "A"×100000}` yields chunk lengths 6, 32768, 32768, 32768, 1696 and 2. Go implementations using `io.Writer` or `iter.Seq` should produce identical content with bounded chunk sizes. Consumers do not depend on exact boundaries.

### encodeJsonBody(value)

Concatenates all chunks from `jsonByteChunks` and returns bytes. The same errors apply.

## libs/json/shared/src/base-encoding.ts

`uint8Array` is a typed view of the platform `Uint8Array` constructor exposing `fromBase64`, `fromHex`, `toBase64` and `toHex`.

| Function | Behavior |
|---|---|
| `encodeBase64(bytes)` | Standard alphabet with `=` padding |
| `encodeBase64url(bytes)` | Alphabet using `-` and `_`, without padding |
| `encodeHex(bytes)` | Lowercase hex |
| `decodeHex(value)` | Either case, no WS. Odd length or a non-hex character raises `SyntaxError` with `Input string must contain hex characters in even length` |
| `decodeForgivingBase64(value)` | Standard alphabet, forgiving decoding |
| `decodeForgivingBase64url(value)` | base64url alphabet, forgiving decoding |
| `decodeCanonicalBase64(value)` | Standard alphabet, strict decoding. Invalid input returns null without throwing |
| `decodeCanonicalBase64url(value)` | base64url alphabet, strict unpadded decoding. Invalid input returns null |

Forgiving decoding rules

- Ignore U+0009, U+000A, U+000C, U+000D and U+0020 anywhere, including between and after padding characters. U+000B and U+00A0 do not count as WS.
- Accept only the specified alphabet. Mixing alphabets is invalid.
- After removing WS, a final group of two or three characters may omit padding. If `=` appears, padding must complete exactly four characters and only WS may follow.
- Accept and discard nonzero unused low bits in the final group. For example, `Zh==` decodes to `f`.
- Empty and WS-only inputs yield empty bytes.

| Error (all `SyntaxError`) | Message |
|---|---|
| Final group with one data character followed by zero, one or two `=` characters | `The base64 input terminates with a single character, excluding padding (=).` |
| Other errors including invalid characters, incorrect padding count or position, `Z===`, `Zg=` and `Zm9v=` | `Found a character that cannot be part of a valid base64 string.` |

V8 supplies the messages. Invalid characters take precedence over final-group checks. The reference classifies errors only by `SyntaxError`. See each calling module.

Strict decoding requires exactly the canonical encoding.

| | `decodeCanonicalBase64` | `decodeCanonicalBase64url` |
|---|---|---|
| Length | Multiple of 4 | Remainder modulo 4 must differ from 1 |
| Padding | Full padding required | `=` forbidden |
| WS | Forbidden | Forbidden |
| Unused final bits | Must be zero | Must be zero |
| Empty string | Empty bytes | Empty bytes |

Equivalently, decoding must succeed and re-encoding must reproduce the input exactly. Go's `encoding/base64` even in `Strict()` mode ignores `\r` and `\n`, so reject them separately.

## libs/json/shared/src/lazy-text.ts

### Constants and local helpers

| Symbol | Behavior |
|---|---|
| `lazyTextInstances` | Private instance set. Checking identity does not read any property. Copies of the properties and proxies around an instance fail the check |
| `INLINE_BASE64_DATA_URL_PREFIX` | ``/^data:([!#$%&'*+\-.^_`\|~0-9A-Za-z]+\/[!#$%&'*+\-.^_`\|~0-9A-Za-z]+)(?:;[^,;]*)*;base64,$/i``, with ASCII-only case folding |
| `fatalUtf8Decoder` | Strict UTF-8 decoding that preserves leading U+FEFF. Invalid input raises `TypeError` with `The encoded data was not valid for encoding utf-8` |
| `jsonWithRawCheck` | Typed view of `JSON.isRawJSON` |
| `isOpaqueLeafObject(value)` | Any `JSON.rawJSON` value or ArrayBuffer view (such as `Uint8Array`). Traversal skips its contents |
| `sha256Hex(bytes)` | Lowercase hex SHA-256 covering only the view's byte range |
| `CANONICAL_BASE64_INLINE_PATTERN` | `/^[A-Za-z0-9+/=]*$/` |
| `VALID_SINGLE_PAD_PREV` | `/^[AEIMQUYcgkosw048]$/`, characters allowed before a single `=` |
| `VALID_DOUBLE_PAD_PREV` | `/^[AQgw]$/`, characters allowed before `==` |
| `trailingPaddingOfInlineText(text)` | Returns the count if all characters from the first `=` through the end are `=` and there are at most two. Returns 0 if there is no `=` and null otherwise |

`sliceEndOutsideSurrogatePair(text, offset, maxChars)` returns `min(text.length, offset+maxChars)`, adding 1 if that position would split a surrogate pair. It checks only the two sides of the cut without validating offset. The same rule applies when `maxChars` is zero.

### Construction and predicates

`isLazyText(value)` checks instance identity. `isTextValue(value)` accepts a string or `LazyText`.

`createLazyText(chunks)` normalizes by discarding empty inline chunks, merging adjacent inline chunks, retaining all blobs (including zero-length and adjacent blobs), and copying and freezing blob references. Without blobs it returns a plain string, or `""` if everything is empty. Thus a `LazyText` always contains at least one blob. Blob fields are not validated.

The frozen rope has a frozen chunk list and shared frozen null-rooted prototype. Its only enumerable string key is `chunks` and its tag is `[object LazyText]`. Native JSON serialization, including nested values and `Response.json`, throws TypeError `Cannot serialize LazyText with JSON.stringify; unspill or serialize via createLazyJsonBody`. Primitive conversion including interpolation throws TypeError `Cannot coerce LazyText to a primitive; unspill it first`.

`concatTextValues(...parts)` yields `""` with no arguments and directly concatenates all-string arguments. Otherwise it flattens all chunks and normalizes them with `createLazyText`. The result is a new value.

`lazy` is a tagged template that interleaves literal segments and arguments under the same rules as `concatTextValues`. It uses decoded (cooked) literals. Go can use `concatTextValues` for this.

`isTextValueNonEmpty(value)` checks string length. For `LazyText` it looks for a nonempty inline chunk or a blob with `textByteLength > 0`.

### canonicalBase64DecodedByteLength(value)

Calculates decoded Base64 byte length from lengths and padding without reading blobs. Returns null for indeterminate or structurally invalid input. It checks **neither** the alphabet nor unused final bits, so `!!!!` yields 3.

For strings, empty input yields 0 and a length indivisible by 4 yields null. If `trailingPaddingOfInlineText` is null, return null. Otherwise return `length/4*3 − padding`.

For `LazyText`, follow these steps.

1. Return null if any `base64-binary` blob's `textByteLength` differs from `ceil(rawByteLength/3)*4`. Check even zero-length blobs.
2. Ignore zero-length chunks. Measure inline chunks in UTF-16 code units and blobs by `textByteLength`. Return null if the accumulated length exceeds the safe integer range, 0 if no nonempty chunks remain and null if the total is indivisible by 4.
3. For each chunk before the last nonempty chunk, return null if an inline chunk contains `=` or a `base64-binary` blob's raw length is indivisible by 3. Allow a penultimate blob whose raw length modulo 3 is 2 if the final chunk is exactly inline `=`. Skip utf8 blobs in this check.
4. Determine padding from the last nonempty chunk.

| Last chunk | Padding |
|---|---|
| utf8 blob | null because the content is unknown |
| `base64-binary` blob | 0, 2 or 1 for raw length modulo 3 equal to 0, 1 or 2 respectively |
| Inline, length ≥2 | `trailingPaddingOfInlineText`, returning null if null |
| Inline, single character other than `=` | 0 |
| Inline `=` | The previous nonempty chunk must be a `base64-binary` blob. Remainder 2 gives 2 and remainder 0 gives 1. Return null for remainder 1, a different chunk kind or no previous chunk |

The result is `totalLength/4*3 − padding`.

### strictBinaryLazyBase64DecodedByteLength(value)

Accepts only `LazyText`. In addition to the previous function's checks, require all of the following or return null.

- Every blob is `base64-binary`.
- Every inline chunk matches `CANONICAL_BASE64_INLINE_PATTERN`.
- If the last nonempty chunk is inline and contains `=`, the first `=` must occur after the start of that chunk and its preceding character must match the applicable `VALID_SINGLE_PAD_PREV` or `VALID_DOUBLE_PAD_PREV`.

Consequently, a value ending in a separate inline `=` always returns null here.

### matchInlineDataUrlPrefix(value)

Recognizes a data URL marked as Base64 without reading blobs. Take the text through the first comma as `header`. It must match `INLINE_BASE64_DATA_URL_PREFIX` in full or the function returns null. The result contains the following fields.

- `header` preserves the original text including the comma.
- `mimeType` contains `type/subtype` in its original case without parameters.
- `rest` contains the unchecked content after the comma. String input yields a string and `LazyText` input yields `LazyText`.

For `LazyText` input, the first chunk must be inline and contain the entire header. `;base64` must be the final parameter without intervening spaces. `data:;base64,` lacks a MIME type and fails to match. Parameters may contain anything except commas and semicolons, including newlines and non-ASCII characters.

### containsLazyText(value)

Traverses arrays and enumerable object properties depth first, returning true at the first `LazyText`. Skips the contents of raw values and bytes. Cycles exhaust the stack.

### Reading blobs

Blob access failures raise `LazyTextBlobError`. A missing store yields `Cannot unspill LazyText without a fileStore`, a null result yields `External lazy-text blob missing: <key>`, and a failed read yields `Failed to read external lazy-text blob: <key>` with the original cause.

`readBlobString` renders the actual bytes as padded standard Base64 for binary blobs or strict UTF-8 preserving U+FEFF for text. Decoder errors propagate unchanged.

`readLazyTextPrefix` takes a nonnegative safe integer budget in UTF-16 units. Invalid budgets raise `RangeError` with `Invalid maxChars for readLazyTextPrefix: <value>`. Zero returns the empty string. Process chunks in order until the budget is met. Extend a cut within a surrogate pair in the current chunk by one unit. Inline text and zero-byte blobs need no store.

For each required blob read at offset zero, capped by rawByteLength. For r remaining units, request 3r+1 UTF-8 bytes, or the declared length if r exceeds 3002399751580330. Binary blobs require 3×ceil(r/4) bytes, or the declared length if r covers textByteLength. Short reads raise `LazyTextBlobError` with `External lazy-text blob truncated: <key> (expected at least <length> bytes, got <actual>)`. Decode all returned bytes before cutting. Only a partial UTF-8 read may defer an incomplete final character.

`readLazyBase64PrefixBytes` requires a store and limits decoded bytes. Read the requested range directly from a sole or sufficiently long initial binary blob. Otherwise collect 4×ceil(bytes/3) characters, reading at most the remaining character count in UTF-8 bytes or three bytes per remaining quartet rounded up for binary. Drop a final incomplete quartet, decode forgivingly and cap the result. `readLazyBase64Bytes` reads a sole binary blob directly or unspills and decodes the full text.

`readCachedBlobString(blob, store, cache)` keys each read by the pair `(fileKey, encoding)`. References with that pair share in-flight and completed reads, including failures. Only a miss requires a store.

### Unspill functions

| Function | Behavior |
|---|---|
| `unspillLazyText(value, store, cache?)` | Returns strings unchanged. Reads all blobs in `LazyText` concurrently and concatenates in chunk order |
| `unspillAllLazyText(value, store, cache?)` | Without `LazyText`, returns the same reference without requiring a store. Otherwise delegates to `unspillAllWithCache` |
| `unspillLazyFields(value, store, match)` | Without `LazyText`, returns the input unchanged. Otherwise delegates to `unspillMatchingFieldsWithCache` with a fresh cache per call |

Omitting `cache` creates a new one per call. Supplying it allows reuse across calls.

`unspillAllWithCache(value, store, cache)` replaces every `LazyText` in the tree with a string. It copies only changed paths. Unchanged arrays and objects retain their original references, raw values and bytes retain identity, and the input stays untouched. Changed objects preserve key order and retain `__proto__` normally.

`unspillMatchingFieldsWithCache(value, store, match, cache)` processes only matching properties.

- Visit object properties, skipping primitives, null, raw values and bytes without invoking `match`.
- If `match(parent, key)` returns true, apply `unspillAllWithCache` to the value's entire subtree.
- If false, retain a `LazyText` value and descend into containers.
- Array elements have no key, so skip `match`. Retain `LazyText` elements and descend into containers. Also retain a root `LazyText`.
- Invoke `match` synchronously in depth-first key order. The `parent` argument is the original object.

Reads start in document order and run concurrently. The first failure to occur ends the entire call. Other reads continue and their results are ignored. Go should wait for or cancel started goroutines and report the earliest error in document order for simultaneous failures to keep results deterministic.

## libs/json/runtime/src/lazy-json.ts

The only export is `jsonReplayableBody`. It compiles a value that may contain `LazyText` into a plan once. Each subsequent `open()` streams from that plan without materializing blobs in memory.

### Constants

| Symbol | Value | Purpose |
|---|---|---|
| `LAZY_JSON_PREFETCH_WINDOW` | 4 | Maximum concurrent open blob streams, including the one being read |
| `NEEDS_JSON_ESCAPE_PATTERN` | Same as in json-encode.ts | |
| `LITERAL_FLUSH_CHARS` | 16384 | Literal buffer flush threshold |
| `LARGE_INLINE_STRING_THRESHOLD_CHARS` | 32768 | Inline strings at this length or longer form separate segments |
| `UTF8_ENCODE_SLICE_CHARS` | 32768 | Code units per emission for large strings |
| `BASE64_ENCODE_BLOCK_BYTES` | 49152 | Raw bytes per Base64 block, a multiple of 3 producing 65536 output bytes |
| `textEncoder` | | WHATWG UTF-8 encoder |

### jsonReplayableBody(value, fileStore?)

1. Run `compileLazyJsonPlan(value)` immediately. Subsequent changes to the value have no effect.
2. If the plan contains blobs and no store was supplied, throw `Error` with `Cannot serialize LazyText JSON body without a fileStore`. Compilation errors take precedence.
3. Return `{contentLength, open}`. The exact byte count `contentLength` is calculated without accessing the store. Each call to `open()` creates an independent stream and rereads the blobs.

Without `LazyText`, output matches `encodeJsonBody(value)`. Otherwise it matches applying `unspillAllLazyText` followed by `encodeJsonBody`.

### compileLazyJsonPlan(rootValue)

Produces segments in document order of kinds `bytes` (already encoded), `inline-string-content` (large string content) and `blob`. Also produces a blob list (including repeated references) and `contentLength`.

Encoding follows `jsonByteChunks`, including `null`, `undefined`, nonfinite numbers and the error messages for bigint and cycles. `replaceJsonValue` is shared with json-encode.ts. A `LazyText` emits one JSON string consisting of an opening quote, each chunk's escaped content and a closing quote.

After each literal piece, flush the buffer as a `bytes` segment if its length is ≥16384. Each quote, comma, colon, bracket, number and short string's content counts as one piece, except that a key's closing quote and colon form one piece together. For string content of length ≥32768 (keys, values or lazy inline chunks), flush first and create a separate segment. Also flush before blobs. Traversal is recursive, so deep nesting exhausts the reference implementation's stack.

`validateBlobRefLengths(blob)` runs for each blob. It checks `rawByteLength`, `textByteLength` and `jsonEscapedByteLength` in order for nonnegative safe integers, throwing `RangeError` with `Invalid ExternalBlobRef <field name> for <key>: <value>` on failure.

An accumulated length beyond the safe integer range raises `RangeError` with `JSON body exceeds safe content length`.

### openJsonStream(plan, fileStore)

Returns a lazy byte stream. No work or prefetch occurs before the first read. Each data read yields one nonempty chunk.

States and transitions

| State | Action on read |
|---|---|
| Pending chunks | Emit the head of the queue |
| Emitting a large string | Encode and enqueue the next slice (up to 32768 code units, preserving surrogate pairs) |
| Reading a blob | Read the next block, convert it and enqueue it. On completion verify lengths, release the window slot and replenish prefetch |
| Fetching the next segment | Emit `bytes` directly. Enter the corresponding state for a large string or blob. Close the stream if no segments remain |

**Prefetch.** At the start of each read and after each blob finishes, call `getStream` in document order until the window contains four streams. The first read starts opening the first four blobs. The fifth opens only after the first finishes. Opens run concurrently and data is consumed in document order. Each occurrence of a repeated key opens separately. Record prefetch failures and report them only when the corresponding blob comes up. Ignore them if the stream ends early.

**Blob content.** Consume each store stream directly, skipping empty blocks.

- For utf8, use a fatal incremental decoder that preserves the BOM and reassembles multibyte sequences across blocks. Emit JSON-escaped output in slices of up to 32768 code units.
- For `base64-binary`, encode with `emitBase64Chunk`.

`emitBase64Chunk(state, chunk, onBytes)` retains a remainder of zero to two bytes. If the remainder and new block together contain fewer than three bytes, just accumulate them. Otherwise complete any pending triplet with new bytes and emit it together with up to 49152 following bytes of whole triplets. Emit remaining whole triplets in 49152-byte blocks and retain any leftover bytes. At end of stream encode the remainder as four padded characters.

**Verification.** Count content toward emitted length before sending it. Fail immediately if the declared length would be exceeded and withhold that block. Check final length again at end of stream. Earlier content may have reached the consumer before verification fails.

All stream errors are `HttpBodySourceError` instances from `libs/http`.

| Case | Message | Cause |
|---|---|---|
| `getStream` rejects or throws synchronously | `Failed to open external lazy-text blob stream <key>` | Original error |
| `getStream` yields null | `External lazy-text blob missing: <key>` | None |
| Cannot acquire a reader, for example because the stream is locked | `Failed to acquire reader for external lazy-text blob stream <key>` | Original error |
| Read failure | `Failed reading external lazy-text blob stream <key>` | Original error |
| Invalid UTF-8 midstream | `External lazy-text blob contains invalid UTF-8: <key>` | Decoder's `TypeError` |
| Incomplete final multibyte sequence | `External lazy-text blob contains invalid UTF-8 at EOF: <key>` | Decoder's `TypeError` |
| utf8 output exceeds declaration | `External lazy-text JSON-escaped length mismatch for <key>: exceeded declared length (<escaped>)` | None |
| utf8 length mismatch at end | `External lazy-text JSON-escaped length mismatch for <key>: expected <escaped>, got <actual>` | None |
| base64 output exceeds `textByteLength` or `jsonEscapedByteLength` | `External lazy-text base64 length mismatch for <key>: exceeded declared length (<text>/<escaped>)` | None |
| base64 mismatch with either declaration at end | `External lazy-text base64 length mismatch for <key>: expected <text>/<escaped>, got <actual>` | None |
| Other error | Original error message or string representation of a non-Error value | Original error |

Count only the emitted string content, excluding quotes. For `utf8` compare the escaped count with `jsonEscapedByteLength`. For `base64-binary` compare with both `textByteLength` and `jsonEscapedByteLength`. Include decoder flush or Base64 padding in the final check before emitting the tail. Equal-length substitutions can pass even when the raw byte count or logical text changes.

**Cancellation and cleanup.** Run cleanup once on consumer cancellation or stream error.

- Discard queued content and stop prefetching.
- Cancel the active blob stream and all open prefetched streams and wait for those cancellations to complete. Use the consumer's reason or the stream's `HttpBodySourceError` as the cancellation reason.
- Do not wait for pending opens. Cancel each stream immediately if opening succeeds and ignore failures.
- `cancelReaderQuietly(reader, reason)` and `cancelStreamQuietly(stream, reason)` ignore cancellation errors. The former always releases the reader lock.

Reads after cancellation report normal completion. After an error, each read returns the same error. Blobs already read to completion are never cancelled. Cancelling before any read leaves the store untouched.

The Go equivalent is `io.ReadCloser`. Both `Close` and ctx cancellation trigger this cleanup. Each goroutine opening a stream closes the resulting stream when it finishes after cancellation.

## Streaming JSON parser

`createJsonSpillStreamParser` takes a FileStore, sync or async `allocateFileKey(encoding)`, `spillSchema`, optional `createTextHasher`, signal and a nullish-default `thresholdBytes` of 131072. A `JsonSpillSchema` permits a string only at a true leaf or a node with `text: true`. Descend via `items` for arrays and own `fields` entries for decoded object keys. Keys stay inline. See [protocol paths](libs-protocols-common.md#spill-schemas).

Call async `feed` sequentially, then `finish`. Both check the signal at entry even on empty input. Preserve Error reasons, otherwise raise AbortError with the stringified reason or `aborted`. Decode each feed strictly as UTF-8 before parsing, preserving a BOM and flushing at EOF. An initial U+FEFF outside a string raises `Unexpected token '﻿' in JSON`. Invalid bytes during feed raise `Invalid UTF-8 byte sequence in JSON stream`. A partial sequence at EOF raises `Incomplete UTF-8 byte sequence at end of JSON stream`. Accept one JSON value with JSON whitespace only. Preserve number spellings via `parseJsonNumberToken`, reprocess number delimiters and accept complete numbers at EOF. Duplicate keys overwrite without undoing earlier writes. Define `__proto__` as an ordinary own data property.

Carry an odd trailing backslash, incomplete Unicode escape and any preceding high-surrogate escape needed to preserve pairs across feeds. Validate released slices as JSON string interiors. Split decoded slices at lone surrogates. Feed boundaries can affect blob segmentation.

1. Buffer eligible well-formed runs through the entire run crossing the UTF-8 byte threshold T. Short and empty values stay inline. Try binary at a minimum of max(4, T) characters.
2. For case-insensitive `data:`, wait for a comma while shorter than 256 units. For a recognized base64 MIME header ending within those 256 units, retain it inline and wait while the payload is a valid short binary prefix. At the minimum length use binary for a valid prefix and UTF-8 otherwise. Otherwise try the whole buffered value for binary.
3. Use UTF-8 for remaining cases, including unresolved headers at closing quote above threshold. Preserve a strictly shorter `extractInlineUrlPrefix` inline. For `data:` keep through the first comma at index below 256 or just the first five units. Other schemes start with an ASCII letter followed by up to 63 ASCII letters, digits or `+.-`, a colon and optional `//`. Preserve case.
4. Require canonical standard base64 with zero unused bits on the aligned prefix. Carry up to three alphabet characters or two plus a potentially canonical `=`. Padding ends binary. Decode the initial aligned prefix together, then aligned segments up to 65536 characters. On invalid input buffer from the start of the offending segment as a fresh UTF-8-only tail. Keep final residual carry inline. A lone surrogate ends the blob, drains pending text and carry inline, stays inline itself and starts another UTF-8-only tail.
5. Stream each blob to a fresh key. Flush UTF-8 runs at 32768 code units or close in slices up to 65536 units, extending by one for a split pair. Hash emitted bytes with `updateBytes`. For binary store decoded bytes and hash original aligned text with `updateUtf8`. Finish the writer before taking the optional digest. Record `fileKey, encoding, rawByteLength, textByteLength, jsonEscapedByteLength, textHash?` in order, excluding inline portions. For escaped length add one byte per quote, backslash, BS, TAB, LF, FF or CR and five per other byte below 32. Normalize with `createLazyText`.

Malformed input raises `JsonStreamParseError`. Preserve causes for invalid or incomplete UTF-8 and invalid string escapes or controls. Propagate allocation and storage failures unchanged. Errors trigger `abort`, which clears pending text and spill state and aborts only the active writer. Completed files remain. Parsing never reads files or commits or closes a pack. Repeated successful finish can return the same root.

## Platform dependencies

| Dependency | Description |
|---|---|
| Reviver source from `JSON.parse`, `JSON.rawJSON`, `JSON.isRawJSON` | Preserve original number text. Error messages come from V8 14.6 (Node 26.15) |
| Own-property order | See “Value model” |
| UTF-16 strings | Lengths, slices and lone surrogates |
| `Uint8Array.fromBase64`, `fromHex`, `toBase64`, `toHex` | TC39 proposal semantics with V8 error messages |
| `TextDecoder` | `fatal: true`, `ignoreBOM: true`, with streaming mode for utf8 blobs in lazy-json |
| Web Streams | `highWaterMark: 0`, pulled on demand |
| `crypto.subtle` | SHA-256 |

Cross-module dependencies include `libs/http`'s `HttpBodySourceError` and `ReplayableBody`. `json-shared` itself has no cross-module dependencies.
