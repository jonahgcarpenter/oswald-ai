package commands

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed command-dispatch failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Only the
// code is ever emitted; the historical message text is preserved verbatim as a
// prefix.
var (
	errNoName       = config.NewCodedError("app_command_no_name", "command definition missing name")
	errOOBExclusive = config.NewCodedError("app_command_oob_exclusive", "out-of-band command cannot be user-exclusive")
	errOOBFence     = config.NewCodedError("app_command_oob_fence", "out-of-band command cannot resolve fence targets")
	errNoPrincipal  = config.NewCodedError("app_command_no_principal", "command request has no valid principal")
)
