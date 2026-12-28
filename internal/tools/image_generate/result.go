package image_generate

import (
	"fmt"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
)

// ResultText describes the cached output and request-local model preview.
// Generated images are never delivered automatically; the model delivers one
// by including its ATTACHMENT:/absolute/path token in the final response.
func ResultText(path string, geometry *llm.ImageGeometry, firstFrame bool) string {
	text := "Image generated successfully. This preview is visible only to you, not to the user, and is not delivered automatically.\n\nImage: " + path
	if geometry != nil {
		text += fmt.Sprintf("\nSource image: %d×%d.", geometry.SourceWidth, geometry.SourceHeight)
	}
	if firstFrame {
		text += "\n\nNote: Showing only the first frame of this GIF; include its ATTACHMENT token in your final response to deliver the original GIF."
	}
	// The geometry note must stay the string suffix for
	// media.RefreshImageGeometryNote, so the attach hint precedes it.
	text += "\n\nThe user cannot see this image. To send it to the user, your final response must include this line:\nATTACHMENT: " + path
	return text + media.ImageGeometryNote(geometry)
}
