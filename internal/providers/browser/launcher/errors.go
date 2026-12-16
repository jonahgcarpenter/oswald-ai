package launcher

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed browser-launcher failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Only the
// code is ever emitted; the historical message text is preserved verbatim as a
// prefix.
var (
	errLaunchCmd      = config.NewCodedError("provider_browser_launch_cmd", "invalid browser launch command")
	errNoChromium     = config.NewCodedError("provider_browser_no_chromium", "browser unavailable: no Chromium found (tried chromium, chromium-browser, google-chrome); install Chromium or set tools.browser.launch_command")
	errCmdNotFound    = config.NewCodedError("provider_browser_cmd_missing", "browser unavailable: launch command not found")
	errProfileCollide = config.NewCodedError("provider_browser_profile_collide", "create browser profile dir: too many collisions")
	errNoProfileRoot  = config.NewCodedError("provider_browser_profile_root", "browser profile root is unavailable")
	errLaunchLocked   = config.NewCodedError("provider_browser_locked", "browser profile is already in use")
	errStartupExit    = config.NewCodedError("provider_browser_startup", "browser exited during startup (missing system libraries? install the Chromium headless-shell dependencies)")
	errNoDebugger     = config.NewCodedError("provider_browser_debugger", "browser debugger did not respond")
)
