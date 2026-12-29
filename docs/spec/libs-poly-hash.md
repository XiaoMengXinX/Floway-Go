# libs/poly-hash behavior specification

Covers `libs/poly-hash/src/index.ts` and maps to the Go package `internal/polyhash`.

This module provides a composable keyed polynomial hash. Combining the digests of `a` and `b` gives the digest of `a‖b` without requiring the original bytes. Externally visible hashes undergo an additional HMAC-SHA-256 step.

## Golden vector format

In addition to the markers in `docs/spec/README.md`, vectors use `docs/spec/libs-json.md`'s `$repeat`, `$concat` and `$pattern` and the following conventions.

- `{"$polyKey":{"secret","domain"}}` represents the key obtained by calling `derivePolyHashKey` with these two arguments. `secret` can be a string or `$bytes`.
- A digest takes the form `{"hash":{"$bigint":"…"},"byteLength":n}`.

The results in `derivePolyHashKey.json` are observable through public functions. `r` is the hash of the bytes `[1,0]` and equals the internal r. `probe` is the digest of `same input`. `finalizedEmpty` and `finalizedProbe` are the corresponding `finalizePolyHashHex` results.

Each scenario in `createPolyHasher.json` supplies the key and initial digest in `args` (`$undefined` means omitted). `ops` lists `[method name, argument?]` pairs in execution order. Each `result` item is `null` for a method returning the hasher itself, the digest for `digest`, or `{"error":{…}}` on failure. Subsequent operations continue on the same hasher. Construction failure produces only `error`.

## Mathematical definition

- The prime is `p = 2^130 − 5`.
- The hash of bytes `b[0..n)` is `Σ b[i] · r^(n−1−i) mod p`. Horner's rule gives `h = h·r + b` starting at 0. Empty input hashes to 0.
- A digest is the pair `(hash, byteLength)`. Leading zero bytes affect only the length, so both components are required.
- Combining digests gives `hash = left.hash · r^right.byteLength + right.hash mod p` and adds their lengths. This operation is associative.

The reference implementation uses blocks, limbs and table lookups for performance. Its results match the formula bit for bit. Go may use another algorithm.

## Types

| Type | Description |
|---|---|
| `PolyHashKey` | Opaque immutable key safe for concurrent sharing |
| `PolyHashDigest` | `{hash: bigint, byteLength: number}`, an internal intermediate value that reveals r and must never be exposed directly |
| `PolyHasher` | Streaming hasher with the methods listed under `createPolyHasher` |
| `PolyHashKeyInternals` | Precomputed data including four limb tables `p0` through `p3`, `rPowers`, `pow2Powers` and `finalizeKey` |
| `PolyAccumulator` | Mutable `{hash, byteLength}` |

Use a digest only with the key that produced it. The library does not check for mismatches. A wrong key silently produces meaningless results.

## Constants

| Symbol | Value | Purpose |
|---|---|---|
| `POLY130_PRIME` | 2^130 − 5 | |
| `POLY130_PRIME_MINUS_ONE` | 2^130 − 6 | Modulus for deriving r and maximum hash value |
| `BLOCK_SIZE` | 1024 | Internal block size in bytes |
| `INLINE_UTF8_THRESHOLD` | 256 | Length threshold for encoding short strings directly |
| `UTF8_ENCODE_SLICE_CHARS` | 5120 | Code units per slice of a long string. Slices preserve surrogate pairs |
| `UTF8_ENCODE_SCRATCH` | 16384 bytes | Reusable encoding buffer, zeroed after use |
| `ONE_SHOT_UTF8_SCRATCH` | 1024 bytes | Buffer reused by `hashUtf8String` and zeroed after use |
| `POW2_BITS` | 53 | Covers all safe integer lengths |
| `TWO32` | 4294967296 | |
| `MASK33_BIG`, `MASK32_BIG` | 2^33 − 1, 2^32 − 1 | Limb widths of 33, 33, 32 and 32 bits |
| `DIGEST_HASH_BYTES`, `DIGEST_LENGTH_BYTES`, `FINALIZE_MESSAGE_BYTES` | 17, 8, 25 | Layout of the finalization message |
| `textEncoder` | | WHATWG UTF-8 encoder that replaces lone surrogates with U+FFFD |
| `KDF_R_TAG` | ASCII bytes of `floway:poly130:r:v1` | |
| `KDF_FINALIZE_TAG` | ASCII bytes of `floway:poly130:f:v1` | |
| `POLY_HASH_KEY_INTERNAL` | Private symbol | Hides internal key fields |
| `EMPTY_POLY_HASH_DIGEST` | `{hash: 0, byteLength: 0}`, frozen | Digest of empty input |
| `POLY_HASH_HEX_PATTERN` | `/^[0-9a-f]{1,33}$/` | |

Module-level scratch buffers rely on single-threaded JavaScript. Go must use local or pooled buffers instead of sharing mutable global buffers. Zero the plaintext before returning a buffer to the pool.

## Key derivation

`derivePolyHashKey(secret, domain)` encodes a string secret as UTF-8 and uses a byte secret directly. It encodes the domain as UTF-8 and allows an empty domain. An empty encoded secret raises `RangeError` with `PolyHash secret must not be empty`.

`deriveSubkeyBytes(tag, domainBytes, secretBytes)` returns the SHA-256 of the following concatenation. `writeU32Be` writes each length as four big-endian bytes.

```
tag ‖ u32be(len(domain)) ‖ domain ‖ u32be(len(secret)) ‖ secret
```

- For r, derive 32 bytes with `KDF_R_TAG` and read them with `bytesToBigIntBe` as a big-endian integer x. Compute `r = x mod (p−1) + 1`, giving a value from 1 through p−1.
- For `finalizeKey`, use the 32 bytes derived with `KDF_FINALIZE_TAG` directly as the HMAC key.

Precompute `rPowers[k] = r^k mod p` for k from 0 through 1024 and `pow2Powers[k] = r^(2^k) mod p` for k from 0 through 52.

## Validation

`assertValidDigest(digest)` checks the following conditions in order.

| Order | Condition | Error |
|---|---|---|
| 1 | hash is not a bigint | `TypeError` with `PolyHashDigest.hash must be a bigint` |
| 2 | hash < 0 or ≥ p | `RangeError` with `PolyHashDigest.hash must be in [0, 2^130 - 6]` |
| 3 | byteLength is not a nonnegative safe integer | `RangeError` with `PolyHashDigest.byteLength must be a non-negative safe integer` |
| 4 | byteLength is 0 but hash is nonzero | `RangeError` with `PolyHashDigest with byteLength 0 must have hash 0n` |

`assertSafeByteLengthAddition(current, delta)` throws `RangeError` with `PolyHash byteLength exceeds Number.MAX_SAFE_INTEGER` if the total would exceed 9007199254740991. `addByteLength(state, delta)` checks before adding.

## Public functions

| Function | Behavior |
|---|---|
| `hashBytes(key, bytes)` | Returns `EMPTY_POLY_HASH_DIGEST` for empty input and the digest defined above otherwise |
| `hashUtf8String(key, text)` | Hashes the WHATWG UTF-8 bytes of `text`. Each lone surrogate becomes `EF BF BD`. The BOM is preserved. An empty string returns `EMPTY_POLY_HASH_DIGEST` |
| `combinePolyHash(key, left, right)` | Validates left, then right. If either length is zero, returns a copy of the other digest. Otherwise applies the combination formula. Throws on total length overflow |
| `finalizePolyHashHex(key, digest)` | Encodes the result of `finalizePolyHashBytes` as 64 lowercase hex digits |
| `formatPolyHashDigestHex(digest)` | Validates and formats the hash in lowercase hex without leading zeros, using `0` for zero. Omits the length |
| `parsePolyHashDigestHex(hex, byteLength)` | Inverts the preceding function. If hex is not a string or fails to match `POLY_HASH_HEX_PATTERN`, throws `RangeError` with `PolyHash digest hex must be 1 to 33 lowercase hex characters`. Then runs `assertValidDigest`. Leading zeros are allowed within the 33-digit limit |

`finalizePolyHashBytes(key, digest)` validates the digest and returns HMAC-SHA-256 keyed by `finalizeKey`. The 25-byte message consists of the 17-byte big-endian hash followed by the 8-byte big-endian byteLength (high 32 bits first).

## createPolyHasher(key, initialDigest?)

Returns a `PolyHasher`. If supplied, `initialDigest` is validated before hashing resumes from that state. Concurrent use of a hasher is unsupported.

| Method | Behavior |
|---|---|
| `updateBytes(bytes)` | Appends bytes. The call consumes or copies the input, so callers may modify it afterward |
| `updateUtf8String(text)` | Appends the UTF-8 bytes of `text`. Each call encodes independently, so splitting a surrogate pair across calls converts each half to U+FFFD |
| `updateDigest(digest)` | Validates and appends a precomputed digest with the same effect as appending its original bytes |
| `digest()` | Returns a snapshot of the current digest. Repeated calls leave subsequent updates unaffected |

The first three methods return the hasher for chaining. Empty input leaves the state unchanged.

Length checks include both committed and buffered bytes and run before writing, so overflow leaves the hasher unchanged. Strings use their exact UTF-8 length. With two bytes remaining, `ab` fits but `abc` and the three-byte character U+4E2D do not. In Go strings stored as WTF-8, a lone surrogate also occupies three bytes, so the length agrees, but the content must be replaced with U+FFFD.

## Internal functions

| Function | Responsibility |
|---|---|
| `createAccumulator()` | Returns `{hash: 0, byteLength: 0}` |
| `exactUtf8ByteLength(text)` | Counts WHATWG UTF-8 bytes, four per surrogate pair and three per lone surrogate. Exact counting is needed only when `text.length*3` exceeds the remaining space |
| `writeU32Be(out, offset, value)` | Writes the low 32 bits of value in big-endian order |
| `bytesToBigIntBe(bytes)` | Reads an unsigned big-endian integer, returning 0 for empty input |
| `absorbFullBlock(state, internals, bytes, offset)` | Absorbs 1024 bytes and increments the length by 1024 |
| `absorbPartialBlock(state, internals, bytes, offset, length)` | Absorbs length bytes comprising less than one block |
| `pushBufferedByte(state, internals, buf, bufLen, byte)` | Writes one byte, absorbing and clearing the buffer when it reaches 1024 bytes. Returns the new buffer length |
| `absorbBytesWithBuffer(state, internals, buf, initialBufLen, bytes)` | Fills the buffer first, absorbs whole blocks directly and buffers the remainder. Returns the buffer length |
| `absorbUtf8StringIntoBuffer(state, internals, buf, initialBufLen, text)` | Encodes the string as UTF-8 and absorbs it as above. Returns the buffer length |
| `combineDigestIntoState(state, internals, right)` | Combines in place. For lengths ≤1024, looks up `rPowers`. Otherwise uses `pow2Powers` for binary exponentiation |

## Platform dependencies

Requires bigint, WHATWG `TextEncoder`, and SHA-256 and HMAC from `@noble/hashes`. Go can use `crypto/sha256`, `crypto/hmac` and either `math/big` or fixed-width integers. There are no dependencies on other modules.
