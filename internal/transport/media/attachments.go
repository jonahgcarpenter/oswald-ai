package media

import (
	"fmt"
	"mime"
	"strings"
	"unicode"
)

const (
	// MaxOutputAttachmentBytes is the maximum size of one in-memory output attachment.
	MaxOutputAttachmentBytes = 25 << 20
	// MaxOutputAttachments is the maximum number of attachments in one response.
	MaxOutputAttachments = 10
	// MaxTotalOutputAttachmentBytes is the maximum aggregate response attachment size.
	MaxTotalOutputAttachmentBytes = 80 << 20
)

// OutputAttachment is a transport-neutral in-memory file returned to a gateway.
type OutputAttachment struct {
	Filename string
	MIMEType string
	Data     []byte
}

// Validate checks that the attachment is safe and bounded for transport delivery.
func (a OutputAttachment) Validate() error {
	filename := strings.TrimSpace(a.Filename)
	if filename == "" {
		return errAttachNameReq
	}
	if filename != a.Filename {
		return errAttachNameSpace
	}
	if filename == "." || filename == ".." || strings.ContainsAny(filename, `/\\`) {
		return errAttachNameBase
	}
	if len(filename) > 255 {
		return errAttachNameLong
	}
	for _, r := range filename {
		if unicode.IsControl(r) {
			return errAttachNameCtrl
		}
	}
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(a.MIMEType))
	if err != nil || mediaType == "" || !strings.Contains(mediaType, "/") {
		return errAttachMIME
	}
	if len(a.Data) == 0 {
		return errAttachData
	}
	if len(a.Data) > MaxOutputAttachmentBytes {
		return fmt.Errorf("attachment exceeds %d bytes: %w", MaxOutputAttachmentBytes, errAttachSize)
	}
	return nil
}

// ValidateOutputAttachments validates per-file and aggregate transport limits.
func ValidateOutputAttachments(attachments []OutputAttachment) error {
	if len(attachments) > MaxOutputAttachments {
		return fmt.Errorf("response exceeds %d attachments: %w", MaxOutputAttachments, errAttachCount)
	}
	filenames := make(map[string]struct{}, len(attachments))
	totalBytes := 0
	for i, attachment := range attachments {
		if err := attachment.Validate(); err != nil {
			return fmt.Errorf("attachment %d: %w", i+1, err)
		}
		if _, exists := filenames[attachment.Filename]; exists {
			return fmt.Errorf("response contains duplicate filename %q: %w", attachment.Filename, errAttachDup)
		}
		filenames[attachment.Filename] = struct{}{}
		totalBytes += len(attachment.Data)
		if totalBytes > MaxTotalOutputAttachmentBytes {
			return fmt.Errorf("response attachments exceed %d total bytes: %w", MaxTotalOutputAttachmentBytes, errAttachTotal)
		}
	}
	return nil
}
