package vertex

var AuthenticateRequestDef = authenticateRequestDef

func ResetTokenCache() { inProcessTokenCache.Clear() }
