package compaction

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed compaction failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Only the
// code is ever emitted; the historical message text is preserved verbatim as a
// prefix.
var (
	errClientRequired = config.NewCodedError("compaction_client", "markdown summarizer LLM client is required")
	errModelRequired  = config.NewCodedError("compaction_model", "markdown summarizer model is required")
	errEmptyOutput    = config.NewCodedError("compaction_empty", "markdown summarizer returned empty output")
	errNoResponse     = config.NewCodedError("compaction_no_response", "markdown summarizer returned no response")
	errNoTurns        = config.NewCodedError("compaction_no_turns", "markdown summarizer has no turns")
	errSummarizerDown = config.NewCodedError("compaction_unavailable", "markdown summarizer is unavailable")
)
