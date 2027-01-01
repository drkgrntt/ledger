package middleware

import "github.com/drkgrntt/appkit/mcpauth"

// MCPPath and each org's own address under it (mcpauth.IsPath) skip the session
// and Origin middleware: their handler authenticates with a bearer token. The
// match is exact.
const MCPPath = mcpauth.Path
