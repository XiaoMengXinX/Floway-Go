# Running Floway-Go

Follow the [quick start](../README.md) from the repository root. The server reads configuration from the process environment at startup. Use a separate API key for each client. The administrator password grants access to the control plane.

## Starting the server

Set `ADMIN_KEY` in the environment of the shell that starts the server or runs Compose. A password manager can generate and store the value. In Bash or Zsh, this alternative to the quick start keeps the value out of shell history.

```sh
printf 'Administrator password: '
read -rs ADMIN_KEY
printf '\n'
export ADMIN_KEY
```

A native build uses Go 1.27.4. SQLite, QuickJS, image processing and compression are part of the binary. The server can run without Node.js or separately installed codec libraries.

## Linux builds and releases

The [CI workflow](../.github/workflows/ci.yml) checks pull requests targeting `main`, pushes to `main` and version tags such as `v1.2.3`. It builds Linux amd64 and arm64 binaries. The `floway-linux-<arch>.tar.gz` artifacts include the Dashboard and SDK in the binary. The `floway-disk-linux-<arch>.tar.gz` artifacts load assets from disk. Both include `LICENSE` and `NOTICE`.

After checks pass, pushes to `main` publish `ghcr.io/xiaomengxinx/floway-go:latest` and `sha-<full-commit>`. Version tags publish the matching image tag and a GitHub Release with both archives and `SHA256SUMS`. Download the checksum file alongside the desired archive and run `sha256sum --check --ignore-missing SHA256SUMS` before extracting it. Deployment is a separate manual step.

## Web assets

The [release pin](../web/release.json) selects one upstream commit, an immutable GHCR image manifest and the layers containing the Dashboard, Plugin SDK and license. The asset tool fetches those layers directly over HTTPS. It checks the image manifest, layer sizes and digests, SDK commit and tarball metadata, and the hash of the complete distribution. It omits source maps. The server never fetches these files at startup.

- `make embed` builds a standalone binary with both the Dashboard and SDK.
- `make build` keeps the files on disk. To move this build, copy `web/app/dist/client` alongside the binary and set `FLOWAY_WEB_DIST_DIR` to the directory containing `index.html`. Set it explicitly when using `-trimpath`.
- `make web` prepares the cache only. All three targets verify the existing cache and download only when the directory is absent. If a different release is cached, move the old directory aside and run `make web` again.

To build a standalone binary without Make, run these commands from the repository root.

```sh
go run ./tools/webassets -fetch
CGO_ENABLED=0 go build -trimpath -tags embed_web -o floway ./cmd/floway
```

For an offline build, pre-cache the Go modules and copy a verified `client` directory into `web/app/dist/`. Alternatively, extract the tarball from the [asset workflow](../.github/workflows/web-assets.yml) into that directory. Run `go run ./tools/webassets` to verify the cache without fetching assets. Plain `go build ./cmd/floway` works with an empty cache for API-only deployments.

## Environment

These defaults apply to a directly launched server. Relative data paths resolve from its working directory.

| Variable | Default | Effect |
|---|---|---|
| `HOST` | `127.0.0.1` | Listen address. An explicitly empty value binds the wildcard address. |
| `PORT` | `8788` | TCP port. Use `0` to let the OS choose a free port. |
| `NODE_ENV` | Unset | `production` requires a nonempty `ADMIN_KEY` at startup. |
| `ADMIN_KEY` | Unset | Password for the seed administrator. Leave the username blank at sign-in. Outside production, leaving this unset allows passwordless administrator access. |
| `RUNTIME_LOCATION` | `LOCAL` | Location label, converted to uppercase. An empty value also selects `LOCAL`. |
| `FLOWAY_DB_PATH` | `./data/floway.db` | SQLite database. `:memory:` discards the database on exit. |
| `FLOWAY_FILES_DIR` | `./data/files` | Persistent file store, including plugin files. |
| `FLOWAY_WEB_DIST_DIR` | Embedded files with `embed_web`, otherwise `web/app/dist/client` in the build source tree | Override the entire Dashboard directory, including its SDK. |
| `FLOWAY_WEB_BROTLI_DIR` | Unset | Private directory of precompressed assets for a binary built with a matching manifest digest. The Docker image uses `/app/web-br`. |
| `FLOWAY_PLUGIN_SDK_DIR` | `api/plugins/sdk` under the Dashboard directory | Override the SDK independently of the Dashboard. Explicit paths take precedence over embedded files. |
| `NODE_EXTRA_CA_CERTS` | Unset | PEM file with additional trusted CA certificates for outbound connections. |
| `FLOWAY_DEBUG_SOCKET` | Unset | Any nonempty value enables socket diagnostics on stdout. |

For a server launched directly, the plugin cache uses the first nonempty value of `TMPDIR`, `TMP` or `TEMP`, falling back to `/tmp`. The default request logger disables color when `NO_COLOR` is set.

## Docker Compose

The image build checks the Dashboard files and Plugin SDK against [web/release.json](../web/release.json). The digest covers the compact JSON map from relative file paths to SHA-256 hashes, sorted by path. It also precompresses eligible Dashboard assets. Keep the original files in `/app/web`. The server can compress them on demand if a precompressed file is missing or its digest differs.

The [image](../Dockerfile) runs in production mode, listens on `0.0.0.0:8788` inside the container and serves the bundled directory at `/app/web`. [Compose](../compose.yaml) requires `ADMIN_KEY`, passes through `RUNTIME_LOCATION` and publishes the container port on all host interfaces by default. Set `FLOWAY_PORT` to change the published port. For local access only, bind the host side to loopback.

```sh
FLOWAY_PORT=127.0.0.1:8788 docker compose up --build -d
```

Compose mounts the logical volume `floway-data` at `/data` for `floway.db` and `files/`. With the default project name `floway`, Docker names the volume `floway_floway-data`. Changing the project name selects a different volume. Check the resolved name with `docker compose config --format json` under `volumes` before moving data. The rendered configuration includes `ADMIN_KEY`, so keep it private.

Keep the volume when recreating the container. Startup applies pending migrations automatically. Before upgrading, stop writes and back up the database and file store together.

## Dashboard sign-in

Set **External URL** in **Site settings** to the public origin of the Dashboard, including the port if needed. Both passkeys and OpenID Connect use this origin. Omit paths, queries and fragments. Keep the origin stable once users register credentials.

### Passkeys

Use an HTTPS domain or `http://localhost` for development. IP addresses cannot serve as a passkey relying party. Users with a password can sign in to the Dashboard to register and manage passkeys. Accounts linked to an external identity sign in through that provider. A registration or sign-in challenge expires after five minutes.

### Single sign-on

Configure OpenID Connect in **Site settings**. Register the Dashboard’s public origin followed by `/login/callback` as the provider’s redirect URI. Use HTTPS except for loopback development. The provider must support the authorization code flow, PKCE and signed ID tokens. Include the `openid` scope. Testing the configuration checks discovery metadata. A browser sign-in also exercises the redirect, client credentials and token validation.

The gateway identifies a user by issuer and subject. The first sign-in creates a local account, a default API key and the selected group memberships. A matching email alone never links accounts. SSO sessions expire after the configured lifetime (168 hours by default). Deleting a user preserves the binding until an administrator releases it.

Treat exported backups as sensitive. Format 40 includes the provider secret, identity claims and passkey records with public keys. The authenticator keeps each private key. Avoid concurrent account changes while importing a backup.

## Checking access

`GET /api/health` is public. After adding an upstream and creating a key in **Services → API keys**, set `FLOWAY_API_KEY` in your client shell to that key. The second request lists models available to the client.

```sh
curl -fsS http://127.0.0.1:8788/api/health
curl -fsS -H "Authorization: Bearer $FLOWAY_API_KEY" http://127.0.0.1:8788/v1/models
```

Use **Agent Setup** for client-specific configuration. If OMP reports `Model not found` before sending a request, check that it loaded the Floway extension. OMP 19.8.15 and 19.8.16 can skip the extension with `--no-tools`.

See [API paths](../internal/gateway/contracts/paths.go) for route aliases and [compatibility notes](known-quirks.md) for runtime differences.
