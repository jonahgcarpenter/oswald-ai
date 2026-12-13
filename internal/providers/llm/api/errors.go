package api

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed model-listing failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errModelsListUnavailable = config.NewCodedError("provider_models_unavailable", "models list unavailable")
	errModelsListOversize    = config.NewCodedError("provider_models_oversize", "models list response oversize")
	errModelsListMalformed   = config.NewCodedError("provider_models_malformed", "models list response malformed")
	errModelsStatus          = config.NewCodedError("provider_models_status", "models list request failed")
	errAsyncState            = config.NewCodedError("provider_async_state", "LLM gateway async submission returned invalid job state")
	errAsyncMismatch         = config.NewCodedError("provider_async_mismatch", "LLM gateway async poll returned mismatched job ID")
	errAsyncNonTerminal      = config.NewCodedError("provider_async_non_terminal", "LLM gateway async poll returned non-terminal status")
	errAsyncNoResult         = config.NewCodedError("provider_async_no_result", "LLM gateway async job completed without a result")
	errAsyncBadStatus        = config.NewCodedError("provider_async_bad_status", "LLM gateway async job failed with invalid HTTP status")
	errAsyncUnknown          = config.NewCodedError("provider_async_unknown", "LLM gateway async poll returned unknown status")
	errEmbedReported         = config.NewCodedError("provider_embed_reported", "LLM gateway embed response reported an error")
	errEmbedEmpty            = config.NewCodedError("provider_embed_empty", "LLM gateway embed response contained no embeddings")
	errEmbedOversize         = config.NewCodedError("provider_embed_oversize", "embedding response oversize")
	errChatReported          = config.NewCodedError("provider_chat_reported", "LLM gateway chat response reported an error")
	errChatEmpty             = config.NewCodedError("provider_chat_empty", "LLM gateway chat response contained no choices")
	errChatStreamErr         = config.NewCodedError("provider_chat_stream_err", "LLM gateway chat stream reported an error")
)
