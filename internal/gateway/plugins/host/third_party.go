package host

import _ "embed"

//go:embed third_party/zod-4.6.7/zod.js
var officialZodSource string

//go:embed third_party/hono-5.0.3/hono.js
var officialHonoSource string

//go:embed third_party/urlpattern-polyfill-10.1.0/urlpattern.cjs
var urlPatternSource string
