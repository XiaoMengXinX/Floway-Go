# gateway/control-plane: proxy

See [gateway-control-plane.md](gateway-control-plane.md) for common rules, [gateway-control-plane-schemas.md](gateway-control-plane-schemas.md) for schemas and [gateway-repo-accounts.md](gateway-repo-accounts.md#proxy) for storage.

Dependencies include `libs/proxy` (`parseProxyUri`, `runProxiedRequest`, `ProxyDialError`, see [libs-proxy.md](libs-proxy.md)), `libs/platform` (`getSocketDial`, `getHttpContentDecoders`), `gateway/repo` (`proxies`, `proxyBackoffs`, `upstreams.getMetaByIds`) and `controlplane/access` (`resolveUpstreamAccesses`).

## 1. Vectors

`isIpV4`, `isIpV6`, `serialize`, `wire` and `constants` use the ordinary format. The rest are route scenarios.

In `testProxy`, the `socket` field describes dialing.

| Field | Meaning |
|---|---|
| `error` | Message on `connect` failure |
| `connect` | Data from the proxy after connection, one read per item followed by EOF |
| `tlsError` | Message on `startTls` failure |
| `tls` | Data from the peer after TLS setup |

`startTls` first tries to read the transport and fails with the read error if that fails. The `trace` records `["connect", host, port]`, `["write", text]`, `["startTls", {host}]`, `["startTls.transportFailed"]`, `["tls.write", text]`, `["write.close"]` and `["tls.write.close"]`. The contract leaves write boundaries and the number of closes unspecified.

## 2. proxies/egress-probe.ts

All `ANCHORS` use port 443 and path `/`.

| Name | Host |
|---|---|
| `ipify` | `api.ipify.org` |
| `aws` | `checkip.amazonaws.com` |
| `ident.me-v6` | `6.ident.me` |

`isIpV4(s)` requires exactly four parts separated by `.`. Each contains one to three ASCII digits with no leading zero (`0` alone is valid) and a value at most 255.

`isIpV6(s)` applies these rules.

1. Require `:`, allow at most one `::` and reject `:::`.
2. If the part after the last `:` contains `.`, it must satisfy `isIpV4` and counts as two groups.
3. Each hexadecimal group contains one to four hex digits.
4. With `::`, the two sides together must contain fewer than eight groups. Otherwise require exactly eight.

Reject brackets, zone IDs and surrounding whitespace.

## 3. proxies/serialize.ts

| Function | Keys in order |
|---|---|
| `proxyRecordToJson(record)` | `id`, `name`, `url` (verbatim, including credentials), `created_at`, `updated_at`, `dial_timeout_seconds` |
| `backoffRowToJson(row, upstream)` | `proxy_id`, `upstream_id`, `upstream: {id, name, kind, hue}`, `fail_count`, `expires_at`, `last_error`, `last_error_at`. Times are Unix seconds |

`backoffRowsToJson(rows, upstreams)` converts rows in input order. For duplicate upstream IDs the last entry wins. A missing upstream throws `Error("Proxy backoff references missing upstream <id>")`. Expired rows are included. Both list routes read backoffs first and then query metadata using the upstream IDs from those rows, preserving repository row order.

## 4. proxies/routes.ts

`proxyUriValidationError(error)` produces `Invalid proxy URI: <message>` after removing the leading `malformed proxy URI: ` from the message.

| route | Behavior |
|---|---|
| `GET /api/proxies`, `listProxies` | Array ordered by `created_at` ascending |
| `GET /api/proxy-options?upstream_id=`, `listProxyOptions` | Sign-in suffices. A missing upstream or a user with neither View nor Edit receives 404 `Upstream not found`. Otherwise returns `[{id, name}]` for all proxies |
| `POST /api/proxies`, `createProxy` | Failure of `parseProxyUri` yields 400. Sets `id` to `shortId("proxy")`, stores `url` verbatim and returns 201 |
| `PATCH /api/proxies/:id`, `updateProxy` | Validates `url` first when supplied, so an invalid URI takes precedence over a missing proxy. A missing proxy yields 404 `Proxy not found`. A null `dial_timeout_seconds` clears the field. If `url` actually changes, deletes all backoff rows for this proxy after saving. Cleanup failure yields 500 with the new URL already in effect. An empty body updates `updated_at` and returns 200 |
| `DELETE /api/proxies/:id`, `deleteProxy` | See below |
| `GET /api/proxies/backoffs`, `listAllBackoffs` | All backoff rows |
| `GET /api/proxies/:id/backoffs`, `listProxyBackoffs` | Rows for this proxy, or `[]` if the proxy is missing |
| `POST /api/proxies/:id/backoffs/reset`, `resetProxyBackoffs` | Deletes the pair when `upstream_id` is supplied, otherwise all rows for this proxy. Always returns `{"ok":true}` without checking existence |

`deleteProxy` follows these steps.

1. If any upstream (including a disabled one) references the ID in its fallback list, return 409 `{"error":"Proxy is referenced by upstreams","referencing_upstream_ids":[…]}`.
2. `proxies.delete` rechecks references in the same statement. If nothing was deleted, query references again. Return the same 409 if any remain, otherwise 404 `Proxy not found`.
3. Success returns 204 with no body.

Step 1 does not require the proxy to exist. Dangling references and references to direct IDs such as `direct_fetch` therefore also yield 409.

### POST /api/proxies/test: testProxy

Uses the submitted URI to contact an IP echo service through the proxy without reading or modifying the database.

1. An invalid URI yields 400.
2. Use `runProxiedRequest` to send `GET /` to port 443 of the chosen anchor (default `ipify`) with TLS to the destination and no custom headers. If supplied, `dial_timeout_seconds` limits the dial phase (multiply by 1000 for milliseconds). Otherwise use the default.
3. All remaining outcomes in the table return 200.

| Condition | Body |
|---|---|
| Status outside 200–299 | `{ok: false, error: "IP check endpoint returned HTTP <status>"}` |
| The first 256 UTF-16 code units of the body, trimmed, do not form an IP address | `{ok: false, error: "IP check endpoint returned a non-IP response: <first 80 code units>"}` |
| The anchor is `ident.me-v6` and the result lacks `:` | `{ok: false, error: "IPv6 check returned an IPv4 address (<ip>); proxy has no IPv6 connectivity"}` |
| Success | `{ok: true, egress_ip: <ip>}` |
| `ProxyDialError` | `{ok: false, error: "[<stage>] <message>"}` without the cause |

Other errors, such as an upstream sending no HTTP response after connection, yield 500.
