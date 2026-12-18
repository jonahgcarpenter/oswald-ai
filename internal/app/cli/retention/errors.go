package retention

import "github.com/jonahgcarpenter/oswald-ai/internal/platform/config"

var errConfigRoot = config.NewCodedError("app_retention_config_root", "invalid configuration root")
