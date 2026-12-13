package docextract

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// errNoUsableOutput carries a fixed error_code so warn/error logs name the
// exact check instead of unknown_error. The message stays identical to the
// historical literal; only the code is ever emitted.
var errNoUsableOutput = config.NewCodedError("docextract_no_output", "pdftotext produced no usable output")
