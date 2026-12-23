package image_generate

import "github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"

// Name is the model-facing image generation tool name.
const Name = "image_generate"

// Definition returns the model-facing image generation contract.
func Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        Name,
		Description: "Generate an image from a text description, or transform an existing image by supplying image_url. For transformations, describe the complete desired final image and the details to retain. Editing affects the whole image and may change faces, geometry, or other details; exact preservation and localized edits are not guaranteed. Returns the image directly in the tool result with its private absolute cache path and source dimensions. The model preview may be downscaled. Images are never delivered automatically; include ATTACHMENT:/absolute/path/to/file in your final response to deliver a generated image.",
		Parameters: llm.ToolParameters{
			Type: "object",
			Properties: map[string]llm.ToolParameterProperty{
				"prompt":       {Type: "string", Description: "Describe the desired final image, including subject, composition, style, lighting, and colors. When editing, clearly describe the change and the existing details to retain."},
				"aspect_ratio": {Type: "string", Description: "Output aspect ratio: landscape is 1280x720, square is 1024x1024, and portrait is 720x1280. When editing, match the source ratio where possible to avoid center cropping.", Enum: []string{"landscape", "square", "portrait"}, Default: "landscape"},
				"image_url":    {Type: "string", Description: "Optional source image: a public HTTPS image URL or an absolute path to a readable image file on disk allowed by the workspace file policy (including other profiles' readable images). Omit to generate a new image from text."},
			},
			Required: []string{"prompt"},
		},
	}
}
