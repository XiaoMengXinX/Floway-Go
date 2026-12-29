package contracts

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// PublicModel is an entry of a model list that satisfies OpenAI and Anthropic
// clients. It has the members id, object ("model"), type ("model"),
// display_name, limits, kind, endpoints and opaqueBlobCompatibilityScope.
// Optional ones are owned_by, created, created_at, pricing, generation,
// aliasedFrom ({selection, targets}, for aliases) and unlisted (only true).
type PublicModel = *jsonx.Object
