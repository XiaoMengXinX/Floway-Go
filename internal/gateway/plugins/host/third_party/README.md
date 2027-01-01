# Server plugin dependencies

QuickJS loads these bundles once per process. The Go build embeds them directly.
Use the exact `zod` and `hono` versions in `package/package.json` from the SDK
tarball pinned by `web/release.json`. The client entry comes from the same Hono
package. Bundle `@hono/zod-validator` with Hono so both use the same
`HTTPException` constructor. The validator version follows the
[gateway validation spec](../../../../../docs/spec/zod-behavior.md).
Keep function names intact for the host export inventory. The URLPattern adapter
uses the CommonJS build of `urlpattern-polyfill`. The [patch script](patch-urlpattern.mjs)
restores the `wss` default port, preserves `__proto__` captures and assigns the
Node constructor error code. String matches use the URL parser's components
directly. Each realm keeps the last successful compilation per component
(eight entries), keyed by source, encoder and case sensitivity. Instances
clone the compiled RegExp and share the read-only parts and capture names.
The script checks every replacement against the pinned source.

To reproduce the bundles, run the following from this directory with Node 26 and npm.

```sh
(
  set -eu
  dest=$PWD
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  cd "$work"
  npm install --ignore-scripts --no-audit --no-fund --no-save --package-lock=false \
    zod@4.6.7 hono@5.0.3 @hono/zod-validator@0.9.1 urlpattern-polyfill@10.1.0 rolldown@1.4.0
  echo 'export * from "zod"; export {default} from "zod";' > z.mjs
  echo 'export * from "hono";export * as client from "hono/client";export {HTTPException} from "hono/http-exception";export {zValidator} from "@hono/zod-validator";' > h.mjs
  for pkg in zod hono; do
    entry=$(printf '%.1s' "$pkg")
    version=$(node -p "require('./node_modules/$pkg/package.json').version")
    dir="$dest/$pkg-$version"
    mkdir -p "$dir"
    node_modules/.bin/rolldown "$entry.mjs" --format iife --name "bundle$entry" \
      --platform browser --keepNames --minify --file "$dir/$pkg.js"
    cp "node_modules/$pkg/LICENSE" "$dir/LICENSE"
  done
  dir="$dest/urlpattern-polyfill-10.1.0"
  mkdir -p "$dir"
  node "$dest/patch-urlpattern.mjs" node_modules/urlpattern-polyfill/dist/urlpattern.cjs > "$dir/urlpattern.cjs"
  tr -d '\r' < node_modules/urlpattern-polyfill/LICENSE > "$dir/LICENSE"
)
```

The validator package declares MIT licensing in its package metadata and README.
Keep the [middleware license](https://github.com/honojs/middleware/blob/main/LICENSE)
in `hono-zod-validator-0.9.1/` alongside the Hono bundle.

On upgrades, update the embed paths in `../third_party.go` and the license entries
in the repository's `NOTICE`. Verify `TestServerImport`, `TestPluginSchemaComposition`,
`TestPluginCreate`, `TestZValidatorTargets`, `TestWebURLPattern` and the plugin
route and archive tests against the new SDK.
