package image_generate

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed ComfyUI failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errComfyURL         = config.NewCodedError("provider_comfy_url", "ComfyUI URL must be HTTP(S) with a host and without userinfo, query, or fragment")
	errComfyTimeout     = config.NewCodedError("provider_comfy_timeout", "ComfyUI generation timeout must be positive")
	errComfyWorkflow    = config.NewCodedError("provider_comfy_workflow", "ComfyUI workflow is required")
	errComfySourcePNG   = config.NewCodedError("provider_comfy_source_png", "ComfyUI image-to-image requires a source PNG")
	errComfyNoSourcePNG = config.NewCodedError("provider_comfy_no_source_png", "ComfyUI text-to-image does not accept a source PNG")
	errComfyUpload      = config.NewCodedError("provider_comfy_upload", "build ComfyUI upload")
	errComfyUploadReq   = config.NewCodedError("provider_comfy_upload_request", "build ComfyUI upload request")
	errComfyUploadRef   = config.NewCodedError("provider_comfy_upload_ref", "ComfyUI upload returned an unexpected image reference")
	errComfyEncode      = config.NewCodedError("provider_comfy_encode", "encode ComfyUI workflow")
	errComfyPromptReq   = config.NewCodedError("provider_comfy_prompt_request", "build ComfyUI prompt request")
	errComfyRejected    = config.NewCodedError("provider_comfy_rejected", "ComfyUI rejected the workflow")
	errComfyPromptID    = config.NewCodedError("provider_comfy_prompt_id", "ComfyUI returned an invalid prompt identifier")
	errComfyHistoryReq  = config.NewCodedError("provider_comfy_history_request", "build ComfyUI history request")
	errComfyFailed      = config.NewCodedError("provider_comfy_failed", "ComfyUI generation failed")
	errComfyNoOutput    = config.NewCodedError("provider_comfy_no_output", "ComfyUI completed without the expected output")
	errComfyFilename    = config.NewCodedError("provider_comfy_filename", "ComfyUI returned an unsafe output filename")
	errComfySubfolder   = config.NewCodedError("provider_comfy_subfolder", "ComfyUI returned an unsafe output subfolder")
	errComfyOutputType  = config.NewCodedError("provider_comfy_output_type", "ComfyUI returned an unsafe output type")
	errComfyImageReq    = config.NewCodedError("provider_comfy_image_request", "build ComfyUI image request")
	errComfyDownload    = config.NewCodedError("provider_comfy_download", "download ComfyUI image")
	errComfyTooLarge    = config.NewCodedError("provider_comfy_too_large", "ComfyUI image exceeds the size limit")
	errComfyMIME        = config.NewCodedError("provider_comfy_mime", "ComfyUI image MIME type does not match its content")
	errComfyImageType   = config.NewCodedError("provider_comfy_image_type", "ComfyUI returned an unsupported image type")
	errComfyImageBad    = config.NewCodedError("provider_comfy_image_bad", "ComfyUI returned an invalid image")
	errComfyCleanupReq  = config.NewCodedError("provider_comfy_cleanup_request", "build ComfyUI cleanup request")
	errComfyCleanupNet  = config.NewCodedError("provider_comfy_cleanup_transport", "ComfyUI cleanup transport failed")
	errComfyCleanupFail = config.NewCodedError("provider_comfy_cleanup_failed", "ComfyUI cleanup failed")
	errRequestFailed    = config.NewCodedError("provider_request_failed", "request failed")
	errJSONTooLarge     = config.NewCodedError("provider_json_too_large", "JSON response exceeded the size limit")
	errJSONInvalid      = config.NewCodedError("provider_json_invalid", "invalid JSON response")
	errWorkflowClone    = config.NewCodedError("provider_comfy_clone", "clone ComfyUI workflow")
	errWorkflowMode     = config.NewCodedError("provider_comfy_mode", "unsupported workflow mode")
	errWorkflowAspect   = config.NewCodedError("provider_comfy_aspect", "unsupported image aspect ratio")
	errWorkflowField    = config.NewCodedError("provider_comfy_field", "ComfyUI workflow field is invalid")
	errWorkflowConn     = config.NewCodedError("provider_comfy_conn", "ComfyUI workflow connection is invalid")
	errWorkflowNode     = config.NewCodedError("provider_comfy_node", "ComfyUI workflow node is invalid")
	errWorkflowDims     = config.NewCodedError("provider_comfy_dims", "dimensions must be multiples of 16")
	errWorkflowPixels   = config.NewCodedError("provider_comfy_pixels", "dimensions exceed the generation pixel limit")
)
