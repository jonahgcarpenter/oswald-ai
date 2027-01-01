package skills

import (
	"os"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
)

func skillDirMode(path string) os.FileMode {
	if layout.ActiveForPath(path) {
		return 0755
	}
	return 0700
}

func skillFileMode(path string) os.FileMode {
	if layout.ActiveForPath(path) {
		return 0644
	}
	return 0600
}
