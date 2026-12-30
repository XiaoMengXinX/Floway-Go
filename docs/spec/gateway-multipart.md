# Inbound multipart requests

## HTTP selection and capture

The host recognizes the multipart/form-data essence independently of the route's JSON spill schema. A missing body or a stream ending after zero bytes yields `none`. A missing or empty boundary selects `invalid-multipart` and bypasses the settings lookup. The host still reads the stream.

A decimal Content-Length in the safe integer range of at least 4 MiB triggers one settings lookup before reading. Otherwise the host buffers chunks until their combined size reaches 4 MiB, then looks up settings once and replays the chunks in order. Smaller requests use the same grammar on contiguous bytes at EOF. An explicit `offloadLargeRequestFields` setting wins, with Cloudflare enabled by default. Large requests use incremental parsing in both modes.

The request dump writer receives each nonempty chunk before parsing, including preamble, headers, epilogue and bytes after syntax errors. A syntax error stops parsing and releases staged files. Reading and capture continue to EOF. A read failure resets capture through the writer's failure path and yields `none`. At EOF the writer finishes before parsing finishes and before pack commit. Storage errors propagate after cleanup.

## Delimiters and headers

Use the first case-insensitive semicolon parameter matching `boundary=` with optional whitespace after the semicolon. Quoted values support backslash escapes. Bare values end at whitespace or a semicolon. Trim trailing whitespace and prefix the UTF-8 bytes with two hyphens.

The opening delimiter starts the stream or follows LF. Later delimiters follow LF within the part. Exclude that LF and its optional preceding CR from the value. A closing suffix of two hyphens ends parsing immediately, even for an empty list. Otherwise allow up to 1024 spaces or tabs followed by LF or CRLF. Treat other matches as content. Retain unresolved candidates across chunks.

Part headers admit 65536 bytes including line endings and the empty line. Decode lines with replacement, split at the first colon, trim names and values and use the last Content-Disposition and Content-Type case-insensitively. Content-Disposition requires form-data, a semicolon and a name. Quoted parameters support backslash escapes. Decode %0D, %0A and %22 in ordinary names and filenames. Extended parameters require UTF-8, a language field between single quotes and valid percent-encoded UTF-8. Last values win, with extended parameters taking precedence. Preserve empty names, duplicates and part order.

## File representation and lifetime

Only explicit Content-Type headers populate the part's content type. A filename, including an empty one, denotes a file with a default media type of text/plain. Explicit nontextual types also denote files. Other values undergo strict incremental UTF-8 validation. Valid text stays in memory and drops one leading BOM. Invalid or incomplete sequences preserve all original bytes as a file, defaulting to application/octet-stream.

With offload enabled, a binary part reaching 131072 bytes streams its buffered prefix and subsequent bytes into a virtual file. This also applies when the final UTF-8 check first detects an incomplete sequence. Each lazy file holds its raw length and one base64-binary blob. Its text and escaped lengths are four times the ceiling of the raw length divided by three. The pack holds raw bytes.

Each request or WebSocket turn uses one UUID. Virtual keys under `inbound-packs/v1/virtual/<uuid>/` use consecutive indices starting at zero and a .bin or .txt suffix. The first write stages `inbound-packs/v1/<sha256-hex-of-api-key-id>/<uuid>.pack`. Only a nonempty committed pack changes the request's file store. HTTP cleanup waits for background work and dump finalization before closing the pack and claiming, deleting and acknowledging its staged file. HTTP collection starts after one hour. WebSocket packs expire after three hours, with collection after four hours. Turn retention follows referenced virtual keys and waits for outstanding turn drains before deleting retired packs.
