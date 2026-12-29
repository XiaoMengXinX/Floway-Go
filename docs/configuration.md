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

Run one of the [startup commands](../README.md). A native build uses Go 1.27.4. The server includes SQLite, QuickJS, image processing and compression, so it can run without Node.js or separately installed codec libraries. The Dashboard and Plugin SDK are files on disk. If you move the binary, copy the entire `web/app/dist/client` tree and set `FLOWAY_WEB_DIST_DIR` to its new location. A build with `-trimpath` cannot reliably find the source tree at runtime.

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
| `FLOWAY_WEB_DIST_DIR` | `web/app/dist/client` in the build source tree | Dashboard directory containing `index.html` and its assets. |
| `FLOWAY_PLUGIN_SDK_DIR` | `api/plugins/sdk` under the Dashboard directory | SDK metadata, skill and tarballs. |
| `NODE_EXTRA_CA_CERTS` | Unset | PEM file with additional trusted CA certificates for outbound connections. |
| `FLOWAY_DEBUG_SOCKET` | Unset | Any nonempty value enables socket diagnostics on stdout. |

For a server launched directly, the plugin cache uses the first nonempty value of `TMPDIR`, `TMP` or `TEMP`, falling back to `/tmp`. The default request logger disables color when `NO_COLOR` is set.

## Docker Compose

The [image](../Dockerfile) runs in production mode, listens on `0.0.0.0:8788` inside the container and serves the bundled directory at `/app/web`. [Compose](../compose.yaml) requires `ADMIN_KEY`, passes through `RUNTIME_LOCATION` and publishes the container port on all host interfaces by default. Set `FLOWAY_PORT` to change the published port. For local access only, bind the host side to loopback.

```sh
FLOWAY_PORT=127.0.0.1:8788 docker compose up --build -d
```

Compose mounts the logical volume `floway-data` at `/data` for `floway.db` and `files/`. With the default project name `floway`, Docker names the volume `floway_floway-data`. Changing the project name selects a different volume. Check the resolved name with `docker compose config --format json` under `volumes` before moving data. The rendered configuration includes `ADMIN_KEY`, so keep it private.

Keep the volume when recreating the container. Startup applies pending migrations automatically. Before upgrading, stop writes and back up the database and file store together.

## Checking access

`GET /api/health` is public. After adding an upstream and creating a key in **Services → API keys**, set `FLOWAY_API_KEY` in your client shell to that key. The second request lists models available to the client.

```sh
curl -fsS http://127.0.0.1:8788/api/health
curl -fsS -H "Authorization: Bearer $FLOWAY_API_KEY" http://127.0.0.1:8788/v1/models
```

Use **Agent Setup** for client-specific configuration. If OMP reports `Model not found` before sending a request, check that it loaded the Floway extension. OMP 19.8.15 and 19.8.16 can skip the extension with `--no-tools`.

See [API paths](../internal/gateway/contracts/paths.go) for route aliases and [compatibility notes](known-quirks.md) for runtime differences.
