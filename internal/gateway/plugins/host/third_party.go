package host

import _ "embed"

//go:embed third_party/zod-4.6.7/zod.js
var officialZodSource string

//go:embed third_party/hono-5.0.3/hono.js
var officialHonoSource string
