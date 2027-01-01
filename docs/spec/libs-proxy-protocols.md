# libs/proxy protocol specification

Covers `libs/proxy/runtime/src/protocols`, corresponding to `internal/proxy`. See [libs-proxy.md](libs-proxy.md) for shared functions, error stages, vector formats and reference defect IDs (D4 through D7).

Multibyte integers are big-endian unless specified otherwise. A write means one transport write. Combine everything marked as a single write in the same operation.

## Common sequence

Each `dial<protocol>` runs in the following order.

1. `assertValidTargetPort(target.port, label)`.
2. `assertValidTargetHost(target.host, label, …)`.
3. Check protocol-specific configuration. On failure, do not connect.
4. `connectOrDialError(socketDial, config.host, config.port, {tls, signal})`.
5. Perform the protocol handshake. On failure close the socket without waiting, ignore close errors and rethrow the original error.

| Function | Label | Host limit | `connect` option `tls` | Returns after |
|---|---|---|---|---|
| `dialHttpConnect` | `CONNECT` | None | `config.tls` | Writing the request |
| `dialSocks5` | `SOCKS5` | 255 | Omitted | Receiving the complete CONNECT reply |
| `dialShadowsocks` | `SS` | 255 | Omitted | Writing the first frame |
| `dialShadowsocks2022` | `SS2022` | 255 | Omitted | Writing the request |
| `dialTrojan` | `Trojan` | 255 | Omitted | Completing outer TLS |
| `dialVlessTcpTls` | `VLESS` | 255 | true | Writing the request header |
| `dialVlessWsTls` | `VLESS` | 255 | true | Completing the WebSocket upgrade and writing the request header |
| `dialReality` | `REALITY` | 255 | Omitted | Completing the REALITY handshake and writing the request header |

`dialHttpConnectInner`, `dialSocks5Inner`, `dialShadowsocksInner`, `dialShadowsocks2022Inner` and `dialTrojanInner` implement step 5 for their respective protocols.

The returned stream prefetches up to one chunk before consumption, so it may store a peer error and report it on the next read.

Encode addresses using `encodeAtypAddress`.

| Protocol | IPv4 | Domain | IPv6 |
|---|---|---|---|
| SOCKS5, SS, SS2022, Trojan | `01` | `03` | `04` |
| VLESS | `01` | `02` | `03` |

## protocols/http-connect.ts

Send authentication when `username` is present, including an empty string. Treat a missing password as empty. A password alone does not trigger authentication.

Send in one write. `<authority>` is `formatHostForUri(target.host):port` and always includes the port.

```
CONNECT <authority> HTTP/1.1\r\n
Host: <authority>\r\n
Proxy-Connection: keep-alive\r\n
[Proxy-Authorization: Basic <base64(UTF-8("username:password"))>\r\n]
\r\n
```

Return immediately after writing. The returned stream exposes the transport's writable side directly, so caller data (such as TLS ClientHello or a plaintext HTTP request) may precede the proxy reply. A background task supplies the readable side.

1. Accumulate data until `\r\n\r\n` appears. After each append look for the terminator first. Fail if absent and the buffer exceeds 65536 bytes.
2. Decode bytes before the terminator as nonfatal UTF-8, stripping an initial BOM and replacing invalid bytes with U+FFFD. The status line precedes the first `\r\n`.
3. Match the status line against `STATUS_LINE`, defined as `^HTTP\/(?:1\.[01]) (\d{3}) (\S.*|)$`. Require a space after the status code. The reason may be empty but cannot begin with whitespace. `.` excludes LF, CR, U+2028 and U+2029.
4. For status 200 through 299, forward bytes after the terminator and all subsequent data unchanged until EOF. Ignore other headers.

All read-side errors below use stage `proxy-handshake`.

| Condition | Message |
|---|---|
| EOF before terminator | `CONNECT: EOF before status (<n> bytes read)` |
| Limit exceeded | `CONNECT response exceeded 65536 bytes without a header terminator` |
| Invalid status line | `CONNECT bad status line: <JSON.stringify(status line)>` |
| Non-2xx status including 1xx | `CONNECT replied <code> <reason>` with trailing whitespace removed |

Propagate transport read errors unchanged. On background task failure report the error on the readable side and close the socket. After consumer cancellation, the next incoming chunk causes forwarding to fail and closes the socket. Until then it stays open.

## protocols/socks5.ts

Use CONNECT only. Credential rules match HTTP CONNECT.

| Step | Client output (one write each) | Server reply |
|---|---|---|
| 1 | `05 01 00` or `05 02 00 02` with credentials | `05 METHOD` |
| 2, only for METHOD `02` | `01 ULEN USER PLEN PASS`, UTF-8 | `01 STATUS` |
| 3 | Result of `buildSocks5ConnectRequest` | `05 REP 00 ATYP BND.ADDR BND.PORT` |

`buildSocks5ConnectRequest(host, port)` returns `05 01 00 <ATYP address> <port:2>` after checking the port with label `SOCKS5`.

BND.ADDR occupies four bytes for ATYP `01` and 16 for `04`. For `03` the following byte gives the length, possibly zero. Discard the BND contents. Replies may use arbitrary chunk boundaries.

All errors below use stage `proxy-handshake` and appear in check order.

| Condition | Message |
|---|---|
| EOF on any read | `SOCKS5: unexpected EOF, want <n> got <buffered>` |
| Method selection version other than 5 | `SOCKS5 bad version in method-select: <v>` |
| METHOD equals `ff` | `SOCKS5 no acceptable methods` |
| METHOD is neither `00` nor `02` | `SOCKS5 unexpected method: <m>` |
| METHOD equals `02` without credentials | `SOCKS5 server demanded user/pass but no creds` |
| Username or password exceeds 255 UTF-8 bytes | `SOCKS5 cred too long` |
| Authentication reply version other than 1 | `SOCKS5 auth bad version: <v>` |
| Nonzero authentication STATUS | `SOCKS5 auth failed status=<s>` |
| CONNECT reply version other than 5 | `SOCKS5 reply bad version: <v>` |
| Nonzero REP | `SOCKS5 connect failed status=<rep>` |
| Nonzero RSV | `SOCKS5 reply RSV byte non-zero (got 0x<two lowercase hex digits>)` |
| Unknown ATYP | `SOCKS5 reply unknown ATYP: <atyp>` |

Numbers are decimal except RSV. Check lengths after the server selects `02`. Check the CONNECT reply immediately upon reading its first four bytes. For EOF, `<n>` is 2 for method selection and authentication replies, 4 for the reply header, 1 for domain length and address length plus 2 for BND. Propagate transport read errors without wrapping.

On success forward subsequent transport data until EOF and expose the transport's writable side directly. On read failure report the error on the readable side and close the socket. See D4 for bytes arriving with the CONNECT reply.

## protocols/shadowsocks-aead.ts

For `leNonce(counter)`, `NONCE_LEN` is 12 bytes in little-endian order. Discard bits above 96.

For `makeAead(kind, key)`, `gcm` selects AES-GCM (128 or 256 according to key length) and `chacha` selects ChaCha20-Poly1305 (IETF, 12-byte nonce). Append the 16-byte tag to the ciphertext. Use no AAD. Decryption failure messages follow.

| Condition | Message |
|---|---|
| Tag mismatch, AES-GCM | `aes-gcm: invalid tag` |
| Tag mismatch, ChaCha20-Poly1305 | `invalid tag` |
| Ciphertext shorter than 16 bytes | `"ciphertext" expected length >= tagLength=16` |

The third case cannot occur in the dialer because it always reads the full fixed length.

## protocols/shadowsocks.ts

For AEAD-2018, `METHOD_KEY_LEN` maps `aes-128-gcm` to 16 and both `aes-256-gcm` and `chacha20-ietf-poly1305` to 32. `TAG_LEN` is 16 and `MAX_PAYLOAD` is `0x3fff` (16383).

Keys

- For `evpBytesToKey(password, keyLen)`, compute `M1 = MD5(password)` and `Mi = MD5(M(i-1) || password)`, concatenate in order and take the first `keyLen` bytes. Encode the password as UTF-8.
- Each direction has a random salt of length `keyLen` and uses `subkey = HKDF-SHA1(ikm = masterKey, salt, info = "ss-subkey", L = keyLen)`.
- Each direction has its own nonce counter starting at zero and incrementing once per AEAD operation.

Both directions use the same wire format.

```
salt[keyLen]
( AEAD(length:2) [18 bytes]  AEAD(payload) [length+16 bytes] )*
```

The first client frame carries `buildSsAddress(host, port)`, i.e. `<ATYP address> <port:2>` (check the port with label `SS` first). Combine it with the salt in one write. `encryptFrame(cipher, payload, baseNonce)` generates one frame using `baseNonce` for the length and `baseNonce+1` for the payload. Write each frame once. Split input into 16383-byte pieces. Empty writes produce no frames.

Read the salt first and derive the receiving subkey. Then read one frame at a time, producing one chunk per frame.

| Condition | Error |
|---|---|
| Length zero or above `0x3fff` | `ProxyDialError`, `proxy-handshake`, `SS: bad payload length <n>` |
| Other failure before first frame completion (decryption, EOF or transport error) | `ProxyDialError`, `proxy-handshake`, `SS handshake decrypt failed: <original message>` with cause |
| Other failure after first frame completion | Original error without wrapping |

EOF comes from the reader labeled `SS`, namely `makeExactReader`, as in `SS: EOF, want 18 got 0`. Even normal peer closure at a frame boundary therefore produces an error instead of stream completion. Responses with EOF-delimited bodies fail. Length-delimited responses are unaffected.

Closing or aborting writes closes the entire socket without half-close. Cancelling reads cancels the transport read side.

## protocols/shadowsocks-2022.ts

`KEY_LEN_2022` maps `2022-blake3-aes-128-gcm` to 16 and the other two methods to 32. `TAG` is 16, `MAX` is `0xffff`, `REQ_HEADER_TYPE` is 0 and `RESP_HEADER_TYPE` is 1. `SUBKEY_CONTEXT_BYTES` contains ASCII text `shadowsocks 2022 session subkey`.

Preconnection checks use stage `config`. Failure of `base64DecodeBytes` (standard alphabet only) gives `SS2022: invalid base64 in PSK` with cause. A length mismatch gives `SS2022: PSK is <n> bytes, expected <keyLen>`. Multilevel PSKs separated by `:` are unsupported.

For each direction `subkey = BLAKE3.derive_key(context = SUBKEY_CONTEXT_BYTES, material = PSK || salt)` produces `keyLen` bytes. Salt length is `keyLen`. Nonce rules match AEAD-2018.

Combine the client request into one write.

```
salt[keyLen]
AEAD( 00  timestamp:8  len:2 )                nonce 0, len is the plaintext variable header length
AEAD( <ATYP address>  port:2  0010  padding[16] )  nonce 1
```

The timestamp is in Unix seconds. `buildSs2022RequestHeader(host, port)` generates the variable header after checking the port with label `SS2022`. Padding is exactly 16 random bytes. Include no initial payload. Draw randomness for salt first, then padding.

For subsequent writes, each piece consists of `AEAD(length:2)` followed by `AEAD(payload)`. Split at 65535 bytes and write each piece once. Empty writes produce no frames.

Server response

```
salt[keyLen]
AEAD( 01  timestamp:8  requestSalt[keyLen]  len:2 )   nonce 0, ciphertext length 11+keyLen+16
AEAD( payload[len] )                                  nonce 1
( AEAD(length:2)  AEAD(payload) )*
```

Skip an empty first payload without producing a chunk. Check in the following order using stage `proxy-handshake`.

| Condition | Message |
|---|---|
| Type other than 1 | `SS2022: bad response type <t>` |
| Absolute difference between current Unix seconds and timestamp exceeds 30 | `SS2022: response timestamp skew <difference>s outside ±30s window` |
| requestSalt differs from this session's salt | `SS2022: salt-echo mismatch` |
| Zero length in a subsequent frame | `SS2022: zero-length payload` |
| Other failure before first payload decryption completes | `SS2022 handshake decrypt failed: <original message>` with cause |

Interpret timestamp as unsigned 64-bit. The signed difference may exceed int64. Propagate failures after the first payload unchanged. EOF uses label `SS2022`. Close, abort and cancellation follow AEAD-2018.

## protocols/trojan.ts

After connecting call `startTls` with `host = sni ?? config.host` (pass bracketed IPv6 unchanged for the platform to strip) and `insecure = allowInsecure`. Leave `verifyHost` and ALPN unset. Wrap failures as an `outer-tls` error with message `outer tls handshake to trojan server failed`.

`buildTrojanRequestHeader(password, target)` first checks the port with label `Trojan`.

```
hex(SHA-224(UTF-8(password)))[56]  0D 0A  01  <ATYP address>  port:2  0D 0A
```

Use lowercase hex with `HEX_CHARS` as the lookup table.

Dial returns the request header as `prefix` without writing it. The entire header must fit in one outer TLS record. For plaintext targets combine it with the HTTP request head in one write. For TLS targets `startTls` writes it separately before the inner handshake. After a successful dial the server sends no protocol-level reply. Header rejection manifests only as connection closure or subsequent handshake failure.

## protocols/vless-core.ts

`vlessFrameOverStream(transport, uuid, target)` serves all three transports. Generate the request header with `buildVlessHeader` and send it in one write separate from later data.

```
00  UUID[16]  00  01  port:2  <ATYP address>
```

Fields in order are version, UUID, zero addons length, TCP command, port and address. Port precedes address. ATYP numbers differ from SOCKS.

`parseUuid(s)` requires exactly 32 hex characters after removing all `-`, without checking `-` positions. Otherwise throw a `proxy-handshake` error with message `VLESS: malformed UUID`. Include the original value only in the cause's `{uuid}`, never in the message. Check after establishing the transport and before writing any VLESS bytes.

`stripVlessReplyPrefix` strips `00 addonsLen addons[addonsLen]` from incoming data, ignores addons and forwards the rest unchanged. The prefix may span arbitrary chunks. If no bytes remain after the prefix, continue reading without emitting an empty chunk. Errors use stage `proxy-handshake`.

| Condition | Message |
|---|---|
| EOF before two bytes | `VLESS reply: EOF before prefix` |
| Nonzero version | `VLESS reply: bad version 0x<hex>`, lowercase without zero padding |
| EOF before addons complete | `VLESS reply: EOF in addons` |

EOF immediately after a complete prefix is normal completion. Propagate transport errors unchanged. Use the underlying writable side directly.

## protocols/vless.ts

`dialVlessTcpTls` connects with `tls: true` and then runs `vlessFrameOverStream`.

`dialVlessWsTls` connects with `tls: true`, calls `wsUpgradeAndFrame` with `host = wsHost ?? config.host`, `path = config.path` and `signal`, then runs `vlessFrameOverStream`. Send the VLESS request header as a separate binary frame and each subsequent write as one masked binary frame. Incoming frame payloads form a continuous byte stream. The VLESS prefix may span frames. Omit the port from the Host header. Empty paths and paths containing forbidden bytes such as spaces fail before writing the upgrade request. Upgrade errors are `HttpProtocolError` without wrapping in `ProxyDialError`, so they neither trigger proxy failover nor record backoff.

Both use `config.host` for SNI and certificate verification. There is no separate `sni` option.

## protocols/reality.ts

REALITY is a TLS 1.3 client. It authenticates to the server via the ClientHello session_id, authenticates the server via an HMAC in the leaf certificate and runs VLESS over application data on success.

Constant `XRAY_VERSION` is `[25, 4, 30]` and `MAX_SHORT_ID_BYTES` is 8. `cryptoInstalled` and `ensureCrypto` install WebCrypto for the TLS library on first use. Go needs no counterparts.

### Configuration checks

Use stage `config` and check in order.

| Condition | Message |
|---|---|
| `base64UrlDecodeBytes(publicKey)` fails | `REALITY: invalid base64 in pbk` with cause |
| Length other than 32 | `REALITY: server pubkey must be 32 bytes, got <n>` |
| shortId exceeds 16 characters | `REALITY: shortId hex must be 0..16 chars, got <n>` |
| shortId is not even-length hex | `REALITY: invalid hex in sid` with cause |

`parseShortId(sid)` performs the last two checks. It returns eight bytes padded on the right with zeros, all zeros for missing or empty input.

### ClientHello

`runRealityHandshake` first generates `buildRealitySessionId(XRAY_VERSION, current Unix seconds, shortId)`.

| Offset | Contents |
|---|---|
| 0–2 | Version triple, low eight bits of each component |
| 3 | 0 |
| 4–7 | Low 32 bits of Unix seconds |
| 8–15 | shortId. Throw `Error("REALITY: shortId must be 8 bytes, got <n>")` unless its length is 8 |
| 16–31 | 0 |

Then draw 32 bytes for client random and generate one X25519 key pair for both key_share and REALITY key agreement.

Handshake message offsets start at the handshake type and exclude the five-byte record header `16 03 03 <len:2>`.

| Offset | Contents |
|---|---|
| 0 | `01`, three-byte length |
| 4 | `03 03` |
| 6 | client random, 32 bytes |
| 38 | `20` |
| 39 | session_id, 32 bytes |
| 71 | cipher suites, 24 bytes as listed below |
| 97 | compression `01 00` |
| 99 | extensions length, two bytes |

Cipher suites appear in order `1303 1302 1301 cca8 cca9 c02f c02b 009c c030 c02c c013 c009`, preceded by the two-byte length `0018`.

Extensions appear in this order.

| type | data |
|---|---|
| `ff01` renegotiation_info | `00` |
| `0000` server_name | `<n+3:2> 00 <n:2> serverName`. Omit the entire extension for an IP serverName |
| `000a` supported_groups | `0002 001d` |
| `0023` session_ticket | Empty |
| `002b` supported_versions | `02 0304` |
| `000d` signature_algorithms | `000e 0807 0403 0503 0804 0401 0501 0601` |
| `002d` psk_key_exchange_modes | `02 00 01` |
| `0033` key_share | `0024 001d 0020 <X25519 public key:32>` |

Omit ALPN, GREASE and padding. The client does not emulate a browser fingerprint. Reject a non-IP serverName if it is empty, contains whitespace, `:` or `%`, starts with `[`, ends with `]`, or every component separated by `.` is empty or numeric (optionally signed decimal or `0x` hexadecimal). Throw `Invalid TLS host identity <serverName>`, which surfaces as `outer-tls`.

Sealing session_id

```
shared  = X25519(client key_share private key, pbk)
authKey = HKDF-SHA256(ikm = shared, salt = random[0:20], info = "REALITY", L = 32)
aad     = buildRealityAad(ClientHello)
sealed  = AES-256-GCM(key = authKey, nonce = random[20:32], aad, plaintext = sessionId[0:16])
```

`buildRealityAad` returns a copy with offsets 39 through 70 zeroed, excluding the record header. `sealed` consists of 16 ciphertext bytes and a 16-byte tag. Write it back at offset 39. The TLS transcript uses the sealed ClientHello.

X25519 failure (including an all-zero shared secret) throws a `config` error with message `REALITY: pbk failed X25519 derive — public key is invalid or off-curve` and cause. TCP is already connected at this point. The dash is U+2014. Internal assertions `REALITY: X25519 privKey not captured` and `REALITY: session_id placeholder mismatch at byte <i>` never trigger in normal operation. The same holds for `REALITY: sealed length <n>`.

### Handshake and server authentication

The rest follows TLS 1.3 with support for `1301`, `1302` and `1303`. Key schedule, transcript, Finished verification and record format follow RFC 8446. Skip verification of the echoed session_id. Never send ChangeCipherSpec and ignore it on receipt. HelloRetryRequest is unsupported. Reply with an empty certificate when the server requests a client certificate. Split application data into 16380-byte records. On KeyUpdate update the receiving key without answering update requests. Ignore NewSessionTicket.

On CertificateVerify, call `verifyRealityLeaf(authKey, leafDer, leafSpki)` in place of certificate chain verification.

1. `extractEd25519RawPubKey(spki)` requires exactly 44 SPKI bytes starting with `ED25519_SPKI_PREFIX`, i.e. `30 2a 30 05 06 03 2b 65 70 03 21 00`, and returns the final 32 bytes. Its errors `Ed25519 SPKI must be 44 bytes, got <n>` and `Ed25519 SPKI prefix mismatch at byte <i>` serve as causes for the first row below.
2. Compare `HMAC-SHA512(authKey, public key)` with the final 64 bytes of the leaf certificate DER in constant time.

| Condition in check order | Message |
|---|---|
| Not Ed25519 | `REALITY: leaf cert is not Ed25519 (REALITY servers always present an Ed25519 leaf)` |
| DER shorter than 64 bytes | `REALITY: leaf cert DER is <n> bytes, cannot hold a 64-byte HMAC tag` |
| Mismatch | `REALITY: server HMAC-SHA512 over leaf pubkey did not match cert signatureValue` |

All use stage `proxy-handshake`. A missing leaf at CertificateVerify is a TLS handshake error. Require signature scheme Ed25519 (0x0807) and verify the server CertificateVerify signature using the authenticated leaf key and the RFC 8446 server transcript context. Reject any failure before processing Finished or sending VLESS. This applies equally to coalesced and separately received records. The server must negotiate TLS 1.3 and present both Certificate and CertificateVerify.

On handshake failure rethrow `ProxyDialError` unchanged. Wrap other errors as an `outer-tls` error with message `REALITY outer tls handshake failed` and cause. Common cause messages include `Fatal alert: <DESCRIPTION>` (e.g. `HANDSHAKE_FAILURE`), `TLS ended before handshake` (EOF), `Unsupported signature algorithm '<b1>,<b2>'` and the caller's abort reason.

### Established stream

| Event | Behavior |
|---|---|
| close_notify or transport EOF | End reads normally and close transport writes. Truncation produces no error |
| Fatal alert | Report `Fatal alert: <DESCRIPTION>` on reads and abort transport writes |
| Record decryption failure | Report the first decryption error on reads and abort transport writes immediately |
| Signal abort | Report the abort reason on reads, abort writes and cancel reads. With `dial` the internal signal no longer fires after dial returns, so only direct calls to `dialReality` expose this behavior |
| Consumer cancels reads | Cancel transport reads. Abort writes for an Error reason, otherwise close normally |
| Consumer closes writes | Close transport writes without sending close_notify |
| Consumer aborts writes | Abort transport writes |
| Write racing with close | Reject the pending write; preserve the first receive failure when present |

### Keys in vectors

`secrets` includes the REALITY server static key, client key_share private key, server ephemeral key and random, `authKey`, leaf private key and DER, and four traffic secrets. After injecting client random (`random[0]`), the key_share private key and `nowMs`, ClientHello should match `clientWrite` byte for byte and the entire transcript can be replayed.

Go's standard `crypto/tls` offers no control over client random, session_id or key_share and cannot replace verification at CertificateVerify. This requires a dedicated TLS 1.3 client or a third-party library with those controls.
