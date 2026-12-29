package common

// FastServiceTier is the spelling that requests OpenAI's accelerated tier.
const FastServiceTier = "priority"

// IsFastServiceTier reports whether tier is a name of OpenAI's accelerated tier.
func IsFastServiceTier(tier string) bool { return tier == FastServiceTier || tier == "fast" }
