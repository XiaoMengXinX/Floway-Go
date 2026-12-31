# Server plugin dependencies

QuickJS loads these bundles once per process. The Go build embeds them directly.
Use the exact `zod` and `hono` versions in `package/package.json` from the SDK
tarball pinned by `web/release.json`. The client entry comes from the same Hono
package. Keep function names intact for the host export inventory.

To reproduce the bundles, run the following from this directory with Node 26 and npm.

```sh
(
  set -eu
  dest=$PWD
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  cd "$work"
  npm install --ignore-scripts --no-audit --no-fund --no-save --package-lock=false \
    zod@4.6.7 hono@5.0.3 rolldown@1.4.0
  echo 'export * from "zod"; export {default} from "zod";' > z.mjs
  echo 'export * from "hono";export * as client from "hono/client";' > h.mjs
  for pkg in zod hono; do
    entry=$(printf '%.1s' "$pkg")
    version=$(node -p "require('./node_modules/$pkg/package.json').version")
    dir="$dest/$pkg-$version"
    mkdir -p "$dir"
    node_modules/.bin/rolldown "$entry.mjs" --format iife --name "bundle$entry" \
      --platform browser --keepNames --minify --file "$dir/$pkg.js"
    cp "node_modules/$pkg/LICENSE" "$dir/LICENSE"
  done
)
```

On upgrades, update the embed paths in `../third_party.go` and the license entries
in the repository's `NOTICE`. Verify `TestServerImport`, `TestPluginSchemaComposition`,
`TestPluginCreate` and the plugin route and archive tests against the new SDK.
