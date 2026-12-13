package mcp

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed MCP failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Messages stay identical
// to the historical literals; only the code is ever emitted.
var (
	errConfigRoot       = config.NewCodedError("mcp_config_root", "invalid configuration root")
	errTokenStoreDown   = config.NewCodedError("mcp_token_store", "token store is unavailable")
	errManagerClosed    = config.NewCodedError("mcp_manager_closed", "MCP manager is closed")
	errOAuthDir         = config.NewCodedError("mcp_oauth_dir", "OAuth token directory is not a safe directory")
	errOAuthLock        = config.NewCodedError("mcp_oauth_lock", "OAuth lock file is not private")
	errOAuthCredential  = config.NewCodedError("mcp_oauth_credential", "OAuth credential is incomplete")
	errOAuthClient      = config.NewCodedError("mcp_oauth_client", "OAuth client record is incomplete")
	errOAuthMetadata    = config.NewCodedError("mcp_oauth_metadata", "OAuth metadata is incomplete")
	errOwnerRequired    = config.NewCodedError("mcp_owner_required", "MCP profile owner is required")
	errServerDuplicate  = config.NewCodedError("mcp_server_duplicate", "duplicate profile MCP server")
	errServerTransport  = config.NewCodedError("mcp_server_transport", "profile MCP server requires exactly one of url or command")
	errStdioTransport   = config.NewCodedError("mcp_stdio_transport", "profile MCP stdio server does not use transport")
	errStdioHeaders     = config.NewCodedError("mcp_stdio_headers", "profile MCP stdio server does not use headers")
	errStdioOAuth       = config.NewCodedError("mcp_stdio_oauth", "profile MCP stdio server does not use OAuth")
	errCommandInvalid   = config.NewCodedError("mcp_command_invalid", "invalid profile MCP command")
	errEndpointInvalid  = config.NewCodedError("mcp_endpoint_invalid", "invalid profile MCP endpoint")
	errHTTPFields       = config.NewCodedError("mcp_http_fields", "profile MCP HTTP server does not use stdio fields")
	errTransportInvalid = config.NewCodedError("mcp_transport_invalid", "unsupported profile MCP transport")
	errOAuthURL         = config.NewCodedError("mcp_oauth_url", "profile MCP OAuth requires a Streamable HTTP url")
	errOAuthHeader      = config.NewCodedError("mcp_oauth_header", "profile MCP OAuth owns the Authorization header")
	errOAuthFlow        = config.NewCodedError("mcp_oauth_flow", "unsupported profile MCP OAuth flow")
)
