# gateway/control-plane: OpenID Connect

See [routing and validation](gateway-control-plane.md), [URL and scope contracts](gateway-contracts.md#single-sign-on), [account projections](gateway-control-plane-accounts.md) and [binding storage](gateway-repo-accounts.md#external-identities).

## Settings

`singleSignOnSettingsSchema` requires a strict object for PUT and import. Validate and serialize in this order without coercion, including disabled drafts.

| Field | Contract |
|---|---|
| `enabled` | Boolean |
| `providerName` | Trim the string, then allow at most 64 Unicode code points (`Provider name must be at most 64 characters`) |
| `issuer`, `clientId`, `clientSecret` | Trim strings. Preserve issuer trailing slashes |
| `scopes` | Trim string, preserving interior whitespace |
| `defaultGroupIds` | Ordered array of positive safe integers, possibly empty. Reject repeats with `Default groups contain duplicates` |
| `sessionTtlHours` | Integer from 1 to 8760. Type, fractional and range errors give `Session length must be a whole number of hours, at most 8760` |

When enabled, apply these checks in order.

1. Collect empty fields under labels `Provider name`, `Issuer URL`, `Client ID`, `Client secret`. Report `Single sign-on cannot be turned on without: <labels joined by comma and space>`.
2. Apply `parseSignInUrl` to the issuer. Errors are `Issuer URL must be an absolute URL` or `Issuer URL must use https, except on a loopback address`.
3. Require `hasOpenIdScope` or report `Scopes must include openid`.

Administrator routes under `/api/single-sign-on` use the following rules.

- GET returns the complete stored settings including `clientSecret`.
- PUT validates the body. Disabled drafts may be incomplete. When enabled, first require a non-null site origin or return 400 `Single sign-on requires External URL to be configured in Site settings.` Then check nonempty defaults against `groups.list`. Any miss yields 400 `One or more default groups no longer exist. Remove them and try again.` Always run fresh discovery when enabled. Save only on success and return the validated object directly.
- POST `/test` uses `singleSignOnTestBody`. Require only a trimmed issuer string with the same URL checks. Ignore extras. Run fresh discovery even while disabled and return `{"ok":true}` without saving.

Both discovery checks validate metadata alone. A `SignInFailure` yields 400 `The identity provider cannot be used: <message>`. Other exceptions propagate.

## Browser routes

Both public handlers set `Cache-Control: no-store` and load SSO and site settings concurrently before handling known failures. The site owns `publicOrigin`, which the strict SSO schema rejects. Enabled SSO with a null site origin raises `single_sign_on_settings is enabled while site_settings.public_origin is null` (500). Disabled SSO yields 404 `{"error":"Single sign-on is not enabled."}`. `loadOidcConfig` parses the issuer as a URL, appends `/login/callback` directly to stored `publicOrigin` for `redirectUri` and multiplies hours by 3600000 for `sessionTtlMs`. Use the configured client credentials, scopes and default groups. Both authorization operations receive the request's background scheduler.

- GET `/auth/oidc/start` accepts optional `return_to` and ignores Origin. Begin authorization, store the attempt cookie and redirect with 302 to the authorization URL. Never forward the destination to the provider. On known failure report it and redirect with 302 to `<publicOrigin>/?sso_error=<code>`, appending the encoded validated destination if present.
  Validate the normalized browser URL, admitting only relative same-origin `/dashboard` or `/dashboard/…` paths with optional query and fragment and a serialized size of at most 2048 bytes.
- POST `/auth/oidc/complete` first validates `oidcCompleteBody` before handler entry. Require an object with a string `callback` of at most 8192 Unicode code points. Keep empty strings and whitespace. Strip extra fields. Return 400 with only `error` containing the first issue or `Invalid input` on schema failure.

Completion proceeds in order.

1. Require exact Origin equality with `publicOrigin` before cookie access. Missing or different gives `rejected` with `sign-in completion must come from <publicOrigin>`.
2. Parse the body's callback query using URLSearchParams, ignoring the POST URL query. Accept a leading question mark, decode percent escapes and plus as space, retain order and duplicates. Take the attempt for the first `state` (even empty). Absent state skips lookup. Missing or invalid attempt gives `expired` with `no sign-in attempt matches this callback`, even on provider refusal.
3. Complete authorization with all parameters and resolve the provider account using current default groups. Then add `sessionTtlMs` to current time and pass the UTC ISO expiry with millisecond precision to `openSession`. Return 200 `{token, user, returnTo}` with the session ID in JSON. The destination is null if the attempt has no valid dashboard path.

### Known failures

Completion returns `{error, code, returnTo}` in that order. Return a destination only from a successfully authenticated attempt cookie. Unexpected exceptions propagate.

| Code | HTTP | Error |
|---|---:|---|
| cancelled | 400 | Sign-in was cancelled or refused by the identity provider. |
| expired | 400 | This sign-in attempt is no longer valid. Start again. |
| provider_unavailable | 502 | The identity provider could not be reached. |
| rejected | 403 | The identity provider response could not be verified. |
| account_removed | 403 | This account was removed. |
| misconfigured | 500 | Single sign-on is not configured correctly. |

Keep `cancelled` and `expired` silent. For each other known browser failure log three arguments once, `[oidc]`, code and diagnostic message. Preserve classified failures across stages. Wrapped errors retain their private cause. For OAuth authorization response and response body errors append a space and compact JSON with `error`, then `error_description`, skipping undefined properties. Otherwise join successive Error messages along the cause chain with `: `. Stop before SyntaxError or a non-Error. For empty messages use the stringified code if present, else the error name. An empty chain gives an empty string. Exclude stacks, raw parse errors and arbitrary properties.

## Attempt cookie

Name each attempt `floway_sign_in_` followed by the first eight bytes of SHA-256 of UTF-8 state as 16 lowercase hex digits. Set `Path=/`, `HttpOnly`, `SameSite=Strict`, `Max-Age=600` and omit Domain. For public origins starting with `https:`, add `Secure` and prefix the name with `__Host-`.

Encode compact UTF-8 JSON in order `state, nonce, codeVerifier, returnTo, expiresAt`. The first three fields are strings; the destination is a validated string or null. Expiry is Unix milliseconds at storage plus 600000. Derive the AES-256-GCM key with HKDF-SHA-256 using UTF-8 client secret, empty salt and UTF-8 info `floway/oidc-sign-in-transaction/2`. Use no additional authenticated data. Encode a fresh random 12-byte IV, ciphertext and 16-byte tag together as canonical unpadded base64url.

Look up the current scheme's name. Absence returns null without deletion. On presence immediately issue a matching empty cookie with `Max-Age=0`, even on failure. Return null for noncanonical encoding, fewer than 28 bytes, GCM OperationError, decrypted state mismatch or `now >= expiresAt`. Propagate other crypto errors and decrypted JSON parse errors. Return the authenticated transaction without expiry or further shape checks. Attempts use no server-side registry. Cookies from the previous format are intentionally rejected; affected sign-ins need to restart.

## Discovery and transport

Use oauth4webapi 3.8.9 behavior. Discovery, token exchange and JWKS requests use platform fetch with OAuth options, null for absent body and a fresh 10000 ms abort signal. Enable insecure HTTP only for HTTP issuers. Fetch exceptions yield `provider_unavailable` with `request to <request URL origin> failed: <diagnostic>`. For status ≥500 await cancellation of any body, then raise `provider_unavailable` with `<request URL origin> answered <status>`. Cancellation failures reach the enclosing stage. Pass other responses to OAuth processing.

`fetchProviderMetadata` performs fresh GET discovery at the issuer path plus `/.well-known/openid-configuration` with a single joining slash. Validate the response and expected issuer, retaining extra metadata. Unclassified discovery failures give `misconfigured`. Apply the following oauth4webapi diagnostics before checking endpoints.

| Response | Diagnostic |
|---|---|
| HTTP 404 | `"response" is not a conform Authorization Server Metadata response (unexpected HTTP status code)` |
| HTTP 200 with invalid JSON | `"response" content-type must be application/json` for `text/html`, `failed to parse "response" body as JSON` for `application/json` |
| Array or null | `"response" body must be a top level object` |
| Missing or empty `issuer` | `"response" body "issuer" property must be a string` or `"response" body "issuer" property must not be empty`, respectively |
| Malformed issuer URL | `Invalid URL` |

Check the metadata in order.

1. Require `authorization_endpoint`, `token_endpoint` and `jwks_uri`. Missing gives `the provider's metadata names no <field>`. Null, non-string, invalid absolute URL or disallowed protocol gives `the provider's metadata has an invalid <field>`. Allow HTTPS and, for HTTP issuers, HTTP. Endpoint hosts need not match the issuer or be loopback.
2. If present, `id_token_signing_alg_values_supported` must be a nonempty string array or give `the provider's metadata has an invalid id_token_signing_alg_values_supported`. If every entry starts with uppercase `HS` or equals `none`, give `the provider signs ID tokens only with <entries joined by comma and space>; choose an RSA or EC signing key for this client`.

Browser start and completion share one successful metadata object keyed by `issuer.href` for strictly less than 300000 ms from success. Another issuer's success replaces it. Coalesce pending requests per issuer. Only the initiator schedules background tracking that resolves on either outcome. Callers receive the shared result or failure. Clear pending state on settlement for immediate retry. Token and signature failures preserve cached metadata. Object reuse preserves the OAuth JWKS cache. A key miss can refresh a set aged at least 60 seconds.

## Authorization

After discovery generate independent OAuth random state, nonce and PKCE verifier. Use URLSearchParams set semantics on the authorization endpoint, retaining unrelated fields and replacing duplicates at their first position. Set `client_id`, `redirect_uri`, `response_type` (`code`), `scope` (configured scopes), `state`, `nonce`, `code_challenge` (unpadded base64url SHA-256 of verifier) and `code_challenge_method` (`S256`) in order. Return serialized href and transaction.

Completion discovers metadata before callback verification. Select `client_secret_post` if the advertised methods include it, otherwise `client_secret_basic` even for absent or null metadata. Selection uses JS `includes`, so strings can match by substring and non-null values without that method can throw outside stage classification.

1. Validate the full OAuth authorization response against server, client ID and expected state, including issuer rules and repeated security parameters. AuthorizationResponseError maps `access_denied` to `cancelled`, `server_error` and `temporarily_unavailable` to `provider_unavailable`, and other codes to `misconfigured`. Other validation errors give `rejected`.
2. Form POST `grant_type=authorization_code`, callback code, configured redirect URI and `code_verifier` to the token endpoint. Send client ID and secret in the form for post authentication or use Basic with OAuth form-encoded credentials. Require a valid response including access token, token type and ID token. Check signing algorithm, required claims, issuer, audience, authorized party, times and nonce. Verify the signature against provider JWKS before accepting claims. Skip UserInfo. WWWAuthenticateChallengeError gives `misconfigured`. ResponseBodyError gives `expired` for `invalid_grant`, otherwise `misconfigured`. Other unclassified errors give `rejected`.
3. Exactly empty `sub` gives `rejected` with `the ID token has an empty subject`. Keep `iss` and `sub` verbatim as issuer and subject. For `preferredUsername` take the first nonblank trimmed string among `preferred_username`, then `email`, else null. Independently choose email from `email`, then `preferred_username`, else null. Trim and lowercase each string candidate and require at most 254 UTF-16 units and Zod email validity. Ignore `email_verified`. Store all validated claims as `idTokenClaims` using JavaScript Number semantics for JSON numbers. Exclude provider tokens.

## Account resolution

Match only issuer and subject. Use `preferredUsername` or, when null, subject for `providerUsername`. For an existing binding first load its active user. Absence gives `account_removed` with `the user bound to this identity (<id>) was deleted`. Refresh only provider username and claims. Keep local profile, groups and keys.

For a new account replace runs outside ASCII letters, digits, underscore, dot and hyphen in the preferred username with one hyphen. Strip edge hyphens, truncate to 64 and use `sso-user` if empty or missing. Preserve case. Try this name, then `-2` through `-100`, shortening the base to fit 64. Start with the normalized account email. On every `provisionUser` call supply current default groups, a fresh ISO timestamp and a new default key with random UUID, name `Default`, `generateApiKeyToken` and `generateServerSecret`.

- `username-taken` advances the candidate. Exhaustion throws `no free username within 100 attempts for a new external user`.
- `email-taken` clears email for all remaining attempts and retries the same name.
- `group-missing` gives `misconfigured` with `a default group (<all configured IDs joined by comma and space>) was deleted`.
- For `created` and `identity-exists` reread the binding. Absence throws `external identity is missing after provisioning reported <result>`. Load the active user for a new binding. For a concurrent winner follow the existing binding refresh path.
