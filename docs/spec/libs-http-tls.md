# libs/http TLS client

This specification covers `tls.ts`. The reference implementation has two TLS paths.

| Deployment | Implementation of `SocketDial.startTls` |
|---|---|
| Node | Native `tls.connect`, specified in platforms/node |
| Cloudflare | `userspaceTls` in this module |

The standalone server uses `httpx.StartNodeTLS` and Go's `crypto/tls` for platform sockets. The separate `httpx.StartTLS` path uses uTLS to construct the ClientHello. Section 3 documents the upstream userspace contract. See [the Go TLS implementation](../../internal/httpx/tls.go) for the shared validation and cancellation logic.

## 1. Go mapping

| Requirement | `tls.Config` |
|---|---|
| SNI | Omit for IP literals. With an IP in `ServerName`, Go omits SNI but still verifies the certificate against the IP |
| Verification identity differs from SNI (`verifyHost`) | Set `InsecureSkipVerify`, then build the chain manually in `VerifyConnection` and verify `verifyHost` |
| `insecure` | Set `InsecureSkipVerify` and skip all identity checks |
| ALPN | Preserve order in `NextProtos`. Omit the extension if unspecified |
| Versions | Both the native path and Go default to TLS 1.2 through 1.3 |
| prefix | Write separately before the handshake, as described below |
| Cancellation | The context covers the handshake and the lifetime of the TLS stream. Cancellation tears down the transport. |

The native path writes the entire prefix before starting the handshake. The userspace path combines the prefix and the first ClientHello record in one write. The Go platform socket writes the prefix before calling `StartNodeTLS`.

The native path uses Node's built-in trust store (118 roots in the local Node 26 installation). The userspace path uses the library's bundled Mozilla list (172 roots). Neither reads the system store. Floway-Go uses [embedded Mozilla roots](../../internal/httpx/trust_store.go) and accepts extra PEM certificates through `NODE_EXTRA_CA_CERTS`.

If the server selects an ALPN protocol the client did not offer, `crypto/tls` fails. All three proceed if the server selects none.

## 2. Certificate identity checks

`tlsCertificateIdentity.json` gives both `userspace` and `node` results for each set of certificate names. The Go platform socket follows the `node` column. Node applies these rules.

- Compare IP identities only against iPAddress SANs using normalized addresses.
- Compare DNS identities case-insensitively, ignoring a trailing dot on the host.
- Use the CN only if there are no DNS SANs.
- Allow wildcards only in the leftmost label, including partial matches (`f*.example.com`). The pattern must have at least three labels.
- The error code is `ERR_TLS_CERT_ALTNAME_INVALID` and the message starts with `Hostname/IP does not match certificate's altnames: `.

The [identity checker](../../internal/httpx/certificate_identity.go) implements these rules because Go's `Certificate.VerifyHostname` ignores the CN and rejects partial wildcards.

The userspace rules are more permissive. Both CNs and DNS SANs participate. Matching is case-sensitive. A `*` can match one label anywhere. If the leftmost label is `*` and the pattern has one extra label, `*.example.com` also matches `example.com`.

## 3. userspaceTls(transport, opts)

| Option | Meaning |
|---|---|
| `host` | Required. Send DNS names in SNI and omit SNI for IP literals |
| `verifyHost` | Verification identity. Defaults to `host` if absent. Preserve an explicit empty string |
| `checkServerIdentity(identity, certificate)` | Replaces the identity check. Returning an Error rejects the certificate. Chain verification still applies. Skipped when `insecure` is set |
| `alpn` | Offer in the given order. Omit the extension for an empty or missing list |
| `insecure` | Skip chain and identity checks |
| `prefix` | Combine with the first write |
| `cipherSuites` | Defaults to `TLS_AES_256_GCM_SHA384`, `TLS_AES_128_GCM_SHA256` |
| `signal` | Active during and after the handshake |

The certificate passed to `checkServerIdentity` (via `toIdentityCertificate`) has DER in `raw` and an array of all CNs in `subject.CN`. The `subjectaltname` field lists DNS names before IP addresses, as in `DNS:a, IP Address:1.2.3.4`. Omit it if there are no SANs.

### Host classification

`tlsHostIdentity.json` covers the following rules. Try IPv4 first, then IPv6, then DNS.

- IPv4 requires exactly four decimal components with no leading zeros, each at most 255.
- IPv6 allows at most one `::` representing at least one zero group. Each group has 1–4 hex digits. An IPv4 suffix is allowed. Zones and brackets are forbidden.
- DNS requires a nonempty string without whitespace, `:` or `%`. It cannot start with `[` or end with `]`. At least one label must be nonempty and nonnumeric (numbers include optionally signed decimal or 0x hex).
- If none match, throw `Error("Invalid TLS host identity {host}")` before writing any bytes.

### ClientHello

The record header is `16 03 03` and the legacy version is `03 03`. Both random and session ID are 32 bytes. Cipher suites are `13 02 13 01` and compression is null only. Extensions appear in this order.

| Type | Contents |
|---|---|
| `ff01` | Single byte 00 |
| `0000` | SNI, omitted entirely for IP addresses |
| `000a` | X25519, X25519MLKEM768 (11ec), P-256, P-384 |
| `0023` | Empty session ticket |
| `002b` | TLS 1.3, TLS 1.2 |
| `000d` | `0403 0503 0804 0401 0501 0601` |
| `002d` | psk_ke, psk_dhe_ke |
| `0033` | One key share for each of the four groups above |
| `0010` | ALPN, only if supplied |

Although the client advertises TLS 1.2, all default cipher suites require 1.3, so the handshake fails with TLS 1.2-only servers. HelloRetryRequest is unsupported and produces `Hello retry not supported. Please re-establish connection`.

### Certificate verification

Check identity first, then walk the chain from the leaf up. At each step, look first for a matching trusted root, then a peer-supplied certificate. As a last resort, use global fetch to download the issuer from the AIA caIssuers URL and cache it in the process. Verification succeeds when the signature verifies and the issuer is a root.

| Condition | Message |
|---|---|
| Identity mismatch | `Certificate is not for host {identity}` |
| Outside validity period | `Certificate {CN} (i: {n}) is outside validity` |
| Missing issuer and no AIA | `Missing issuer for certificate {CN} (i: {n})` |
| Issuer outside validity period | `Issuer Cert {CN} is not within validity period` |
| Signature mismatch | `Verification of {CN} failed by issuer {CN} (i: {n})` |

The userspace path skips revocation, basicConstraints, keyUsage and extendedKeyUsage checks. The Go client checks certificate constraints and server usage. Go's `x509.Verify` does not perform revocation checks or download missing intermediates via AIA.

### Lifecycle

1. If the signal has already aborted, fail with `signalAbortReason` without acquiring the transport.
2. Acquire both directions, start the handshake and read in the background.
3. On handshake failure, cancel the transport read half with the error, release the writer and rethrow. A peer disconnect before the handshake produces `TLS ended before handshake`, a fatal alert produces `Fatal alert: {name}` and an ALPN mismatch produces `Server selected unsupported ALPN: "{name}"`.
4. On success, return a plaintext duplex stream. Each write splits data into 16380-byte records and waits for encryption. Underlying transport write errors surface asynchronously on the stream.

| Post-handshake event | Result |
|---|---|
| close_notify or transport EOF | End reads normally and close the transport write half. EOF without close_notify also counts as normal completion |
| Read, decryption or write error | Error the readable side and abort the transport write half |
| Signal abort | As above, using the abort reason as the error. Also cancel the transport read half |
| Consumer cancels reads | Cancel the transport read half. Abort the write half if the reason is an Error, otherwise close it |
| Close or abort the writable side | Close or abort the transport write half accordingly |

The first close takes effect. Discard subsequent plaintext. Closing sends no close_notify. Remove the signal listener on every close path.

Log teardown errors only when environment variable `DEBUG_USERSPACE_TLS` is nonempty, using `console.debug` with prefix `[userspace-tls] teardown:`.

In Go, EOF without close_notify yields `io.ErrUnexpectedEOF` or `io.EOF` depending on the truncation point. HTTP bodies read until EOF depend on this result. Follow the native path.
