# libs/platform: Image dimensions

Corresponds to `image-processor.ts` in Go package `internal/platform`. The reference uses npm package `image-size` 2.3.0 for format detection. The standard library's `image.DecodeConfig` supports fewer formats and performs additional validation, producing different results that preclude substitution.

## 1. WEBP_QUALITY

Constant 82, used for all re-encoded images.

## 2. fitWithin({width, height}, caps)

`caps` contains optional `maxLongEdge`, `maxShortEdge`, and `maxArea`. Compute the following candidate ratios for the supplied caps.

- Always include 1
- `maxLongEdge / max(w, h)`
- `maxShortEdge / min(w, h)`
- `sqrt(maxArea / (w * h))`

Use the minimum as scale. If scale ≥ 1, return the input unchanged. Otherwise compute each dimension as `round(edge * scale)`, where round is `floor(x + 0.5)`. The result can be 0. If any ratio is NaN, both dimensions are NaN. With no caps, NaN inputs pass through unchanged. Use float64 throughout and preserve multiplication order.

## 3. dimensionsFromBytes(bytes)

Returns `{width, height}` or null for an unknown format, parse failure, out-of-bounds access, or either dimension being undefined. It never throws. Dimensions may be 0 or even NaN (PNM only). Rotation metadata such as EXIF **does not affect** the returned dimensions.

Offsets below are zero-based. Any out-of-bounds read fails the current format. During validate this counts as a mismatch. During calculate the whole function returns null without trying further formats.

### Detection order

Select candidates by the first byte and validate them in order.

| First byte | Candidates |
|---|---|
| 00 | cur, heif, ico, jp2, jxl, tga |
| 38 | psd |
| 3C | svg |
| 42 | bmp |
| 44 | dds |
| 47 | gif |
| 49 | tiff, jxr |
| 4D | tiff |
| 50 | pnm |
| 52 | webp |
| 69 | icns |
| 89 | png |
| AB | ktx |
| FF | j2c, jpg, jxl-stream |

If no candidate matches or there are none, try every format in this order: bmp, cur, dds, gif, heif, icns, ico, j2c, jp2, jpg, jxl, jxl-stream, jxr, ktx, png, pnm, psd, svg, tga, tiff, webp. The first format to pass validate performs the calculation.

### Simple formats

| Format | validate | width | height |
|---|---|---|---|
| bmp | `BM` at 0 | u32le@18 | abs(i32le@22) |
| dds | `DDS ` at 0 | u32le@16 | u32le@12 |
| gif | `GIF8` at 0, `7` or `9` at @4, `a` at @5 | u16le@6 | u16le@8 |
| j2c | `FF 4F FF 51` | u32be@8 | u32be@12 |
| ktx | `KTX 11` or `KTX 20` at 1 | u32le@36 (11), @20 (20) | immediately following u32le |
| psd | `8BPS` at 0 | u32be@18 | u32be@14 |

The ktx version depends on whether @5 is `1`.

**png** requires `PNG\r\n\x1a\n` at 1 and ignores the first byte. Offset 12 must contain `IHDR`, or if it contains `CgBI`, offset 28 must contain `IHDR`. A matching signature with a wrong chunk name throws a non-bounds error and the entire function returns null. Read u32be@16 and @20 for ordinary PNG, @32 and @36 for CgBI. Before reading dimensions, scan for the eXIf chunk starting at 8. While `offset + 8` is less than the total length, read a u32be length, stop at `eXIf`, `IDAT`, or `IEND`, otherwise advance by `12 + length`. The scan does not affect dimensions and EXIF parsing handles bounds safely, so Go may omit it.

**tga** requires @1 (colour map type) ≤ 1 and @2 in {1, 2, 3, 9, 10, 11}. For type 1 or 9, @1 must be 1. Otherwise @1, the u16le values at @3 and @5, and @7 must all be 0. @16 must be in {8, 15, 16, 24, 32}. Width is u16le@12 and height is u16le@14.

**ico, cur** require u16le@0 to be 0, u16le@4 (count) to be nonzero, and u16le@2 to be 1 (ico) or 2 (cur). Fail if `6 + 16 * count` exceeds the total length. Each entry starts at `6 + 16 * i`. The first byte gives width and the second gives height, with 0 representing 256.

**icns** requires `icns` at 0. File length is u32be@4. Entries start at 8, each with a 4-byte type followed by a u32be length. Continue while the offset is below both the declared and actual lengths. Fail for an incomplete length field, a length below 8, an unknown type, or no entries. The table maps types to side lengths.

| Side length | Types |
|---|---|
| 16 | `icm#` `icm4` `icm8` `ic04` `ics#` `ics4` `ics8` `is32` `s8mk` `icp4` |
| 32 | `ICON` `ICN#` `ic05` `icl4` `icl8` `il32` `l8mk` `icp5` `ic11` `ic12` |
| 48 | `ich#` `ich4` `ich8` `ih32` `h8mk` |
| 64 | `icp6` |
| 128 | `it32` `t8mk` `ic07` |
| 256 | `ic08` `ic13` |
| 512 | `ic09` `ic14` |
| 1024 | `ic10` |

**Multiple dimensions**. When ico, cur, icns, or heif yields multiple sizes, select the largest area, breaking ties in favor of the earliest entry.

### jpg

Validation requires u16be@0 to be `FFD8`.

1. If the total length is ≥ 10, @2 is FF, and @3 is C0, C1, or C2, height is u16be@7 and width is u16be@9.
2. Otherwise start at offset 4 and loop while offset is below the total length.
   - Let L be u16be@offset. Fail if `offset + L` or `offset + L + 9` exceeds the total length.
   - If the byte at `offset + L` is not FF, increment offset by 1 and continue.
   - If offset + 2 contains `Exif`, parse EXIF orientation. It leaves dimensions unchanged but an out-of-bounds read can fail the entire operation. The block length is `L - 2`. Fail if L is below 2 or the block has fewer than 8 bytes.
   - If the next byte is C0, C1, or C2, return success with height u16be@`offset + L + 5` and width u16be@`offset + L + 7`.
   - Otherwise advance offset by `L + 2`.
3. Fail if the loop ends without a match.

Other SOF markers such as C3 are unrecognized.

### webp

Validation requires `RIFF` at 0, `WEBP` at 8, and `VP8` at 12.

| At 12 | Condition | width | height |
|---|---|---|---|
| `VP8X` | All bits masked by `C0` and `01` at @20 must be zero or parsing fails | 1 + u24le@24 | 1 + u24le@27 |
| `VP8 ` | @20 differs from 2F | i16le@26 & 3FFF | i16le@28 & 3FFF |
| `VP8L` | @23–25 differ from `9D 01 2A` | 1 + ((@22 & 3F) << 8 \| @21) | 1 + ((@24 & 0F) << 10 \| @23 << 2 \| (@22 & C0) >> 6) |

All other cases fail. Reading @23 before testing the VP8L condition causes a bounds failure on insufficient data.

### tiff, jxr

The first four tiff bytes must be `II*\0`, `MM\0*`, `II+\0`, or `MM\0+`. `MM` denotes big-endian. Version 43 denotes BigTIFF and requires u16@4 to be 8 and u16@6 to be 0.

| | Classic | BigTIFF |
|---|---|---|
| First IFD offset | u32@4 | u64@8 |
| Entry start | offset + 2 | offset + 8 |
| Entry length, value position | 12, +8 | 20, +12 |
| count | u32@+4 | u64@+4 |

Ignore the entry count field. Continue while `entry start + entry length` is **strictly less than** the total length, stopping at tag 0. Record only entries with count 1 and type SHORT(3) or LONG(4), plus LONG8(16) for BigTIFF. Later entries overwrite duplicate tags. Fail if LONG8 exceeds 2^53−1. Tag 256 gives width and 257 gives height. Fail if either is missing or zero.

jxr starts with `49 49 BC 01`. The IFD offset is u32le@4 and the entry count is u16le. Each entry spans 12 bytes. For u16le tag BC80, u32le@+8 gives width, and for BC81 it gives height. Missing dimensions default to 0 without failure.

### ISO box formats

To find a box given a start offset and name, stop if fewer than 4 bytes remain. If the u32be length is below 8, advance 8 bytes and continue. Stop if fewer than 8 bytes or fewer than the declared box length remain. Return on a name match, otherwise advance by the box length. Special meanings of lengths 0 and 1 are unsupported.

- **jp2** requires `jP  ` at 4 and `jp2 ` at +8 in the `ftyp` box found from 0. Find `jp2h` from 0 and `ihdr` from its +8. Height is u32be@+8 and width is @+12.
- **jxl** requires `JXL ` at 4 and `jxl ` at `ftyp`+8. Prefer the `jxlc` payload. Otherwise concatenate up to 16 bytes from successive `jxlp` boxes, stripping each 8-byte box header and 4-byte sequence number. Fail if a box length is below 12 or neither kind exists. Calculate dimensions as for jxl-stream.
- **heif** requires `ftyp` at 4 and a brand (+8) of avif, avis, mif1, msf1, heic, heix, hevc, or hevx.

Compute heif dimensions as follows.

1. Find `meta` from 0, `iprp` from meta + 12, and `ipco` from iprp + 8. Fail if any is missing.
2. Visit ipco child boxes in order, numbering properties from 1. Stop if fewer than 8 bytes remain, the length is below 8, or the box extends beyond ipco. Record each `ispe` (fail if shorter than 20, width u32be@+12, height @+16) and each `clap`.
3. For each ispe, derive initial dimensions by applying the first clap after it and before the next ispe, retaining the original dimensions if unavailable or unusable. Locate the next ispe by box search bounded by the end of ipco.
4. Search for `ipma` from the end of ipco. It must fit within iprp. Flags are u8@+11, entry count is u32be@+12, and entries start at +16. With the low flag bit set, read a u32 item id and use the low 15 bits of each u16 association. Otherwise read a u16 id and use the low 7 bits of each u8 association. The byte following the id gives the association count. Treat any incomplete read as absence of the entire ipma. Later entries overwrite duplicate ids.
5. With ipma, find the first entry containing each ispe's property number. Apply the first associated clap, using the original dimensions if that clap is unusable or none is associated. If no entry matches, retain the result of step 3.
6. Fail if there is no ispe. For multiple sizes, use the multiple dimensions rule.

If `pitm` exists (search from meta + 12), also read its version byte and item id. Out-of-bounds reads fail. The values affect only rotation.

Applying clap requires at least 40 bytes. Four successive u32be values starting at +8 give the width numerator, width denominator, height numerator, and height denominator. A zero denominator or a rounded dimension ≤ 0 or larger than the original makes the clap unusable.

### jxl-stream

Validation requires initial bytes `FF 0A`. Read bits in little-endian order from the third byte.

1. Read small (1 bit).
2. For height, use `8 * (1 + 5-bit value)` if small. Otherwise use 2 bits to select a width of 9, 13, 18, or 30 bits and compute `1 + value of that bit width`.
3. Read ratio (3 bits).
4. For width with ratio 0, use `8 * (1 + 5-bit value)` if small, otherwise use the non-small height encoding. For ratios 1–7 compute `floor(height * r)` in float64, with r respectively 1, 1.2, 4/3, 1.5, 16/9, 5/4, or 2.

Fail if too few bits remain.

### pnm

The first two bytes are P1–P7 or PF.

For formats other than P7, read two tokens starting at byte 2. Whitespace consists of SP, HT, LF, and CR. A `#` anywhere starts a comment through LF or CR, even inside a token, without ending it. The newline ending the comment does not separate tokens. Count a partial token at the end of the data. Fail with fewer than two tokens. Parse width then height with `parseInt(…, 10)`. Nonnumeric input yields NaN.

For P7, split lines at LF or CR and ignore lines longer than 16 bytes. Split each line on spaces, take the first two parts, and lowercase the key. Stop once width and height are both nonzero. Otherwise fail.

### svg

For validation, decode the first 1000 bytes as UTF-8 and match `<svg\s([^>"']|"[^"]*"|'[^']*')*>`. For calculation, repeat the match over the full text and examine only that tag.

- `width` and `height` use the case-sensitive pattern `\sname=(quote)([^%]+?)same quote`. Values containing `%` do not match.
- `viewBox` uses the same form, case-insensitively, allowing `%`.

Lengths must match `^([0-9.]+(?:e\d+)?)(unit)?$`. Multiply by the unit factor and round, treating nonfinite results as undefined. The factors are px 1, in 96, cm 96/2.54, mm 9.6/2.54, m 9600/2.54, pt 96/72, pc 96/72/12, em 16, and ex 8. Use the listed `pc` factor even though CSS uses 16.

- If width and height are both nonzero, use them directly.
- Otherwise, if viewBox exists, trim and split on whitespace or commas. Parts 3 and 4 give width and height. Set ratio to width/height. Given only width, compute height as `floor(width / ratio)`. Given only height, compute width as `floor(height * ratio)`. Given neither, take the viewBox dimensions, which may be undefined and yield null.
- Otherwise fail.

Go's RE2 lacks backreferences, so use separate patterns for single and double quotes.
