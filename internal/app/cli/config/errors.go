package config

import (
	platformconfig "github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// errConfigRoot carries a fixed error_code so warn/error logs name the exact
// check instead of unknown_error. The message stays identical to the
// historical literal; only the code is ever emitted. The platform import is
// aliased because this package is also named config.
var errConfigRoot = platformconfig.NewCodedError("app_config_root", "invalid configuration root")
