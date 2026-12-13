package mcp

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed CLI failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Only the code is ever
// emitted; the historical message text is preserved verbatim as a prefix.
var (
	errConfigRoot     = config.NewCodedError("app_mcp_config_root", "invalid configuration root")
	errUnknownProfile = config.NewCodedError("app_mcp_profile", "unknown profile")
	errKeyValue       = config.NewCodedError("app_mcp_keyvalue", "must look like key=value")
	errServerSpec     = config.NewCodedError("app_mcp_server_spec", "server needs exactly one of --url or --command")
)
