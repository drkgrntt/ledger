package middleware

// MCPPath skips the session and Origin middleware: its handler authenticates
// with a bearer token. The match is exact.
const MCPPath = "/mcp"
