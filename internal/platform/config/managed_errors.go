package config

// Typed managed-config file failures. Each sentinel carries a fixed
// error_code so warn/error logs name the exact check instead of
// unknown_error. Messages stay identical to the historical literals; only the
// code is ever emitted. Codes reuse the established config_* family.
var (
	errManagedPathRequired = NewCodedError("config_path_required", "path is required")
	errManagedRootInvalid  = NewCodedError("config_root_invalid", "invalid configuration root")
	errManagedEnvInvalid   = NewCodedError("config_env_invalid", "environment file is not valid")
	errManagedEnvMissing   = NewCodedError("config_env_unavailable", "environment file unavailable")
	errManagedEnvTooLarge  = NewCodedError("config_env_too_large", "environment file exceeds size limit")
	errManagedUnavailable  = NewCodedError("config_file_unavailable", "configuration file unavailable")
	errManagedTooLarge     = NewCodedError("config_file_too_large", "configuration file exceeds size limit")
	errManagedYAML         = NewCodedError("config_yaml_invalid", "configuration file is not valid YAML")
	errManagedDiscordID    = NewCodedError("config_identity_invalid", "invalid Discord identity")
	errManagedIMessageID   = NewCodedError("config_identity_invalid", "invalid iMessage identity")
	errManagedServerSpec   = NewCodedError("config_mcp_invalid", "server needs exactly one of --url or --command")
	errManagedTransport    = NewCodedError("config_mcp_invalid", "specify exactly one transport: url or command, not both")
	errServerUnknown       = NewCodedError("config_mcp_unknown", "unknown MCP server")
	errServerExists        = NewCodedError("config_mcp_exists", "MCP server already exists")
	errAuthShape           = NewCodedError("config_mcp_auth", "auth must be oauth or none")
	errManagedHomeRoot     = NewCodedError("config_home_root", "oswald: --root does not match current profile scope")
	errManagedProfileName  = NewCodedError("config_profile_name", "invalid profile name")
	errManagedProfileScope = NewCodedError("config_profile_scope", "oswald: --profile does not match current profile")
	errManagedGlobalScope  = NewCodedError("config_global_scope", "oswald: global configuration can only be changed from the default profile scope")
	errUnknownPath         = NewCodedError("config_path_unknown", "unknown path")
	errUnknownProfile      = NewCodedError("config_profile_unknown", "unknown profile")
	errVariableName        = NewCodedError("config_variable_name", "invalid variable name")
	errProfileName         = NewCodedError("config_profile_name", "invalid profile name")
	errUnknownVariable     = NewCodedError("config_variable_unknown", "unknown variable")
	errIdentityPlatform    = NewCodedError("config_identity_platform", "unsupported identity platform")
)
