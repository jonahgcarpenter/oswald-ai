package agent

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
	_ "golang.org/x/image/webp"
	"golang.org/x/sys/unix"
)

// attachmentTokenPattern matches ATTACHMENT:/absolute/path tokens in final
// model text. The plural spelling (ATTACHMENTS:) is accepted as the same
// token, and whitespace between the colon and the path is tolerated because
// models frequently emit "ATTACHMENT: /path" with a space.
// Only absolute paths match; relative paths and bare words are left alone.
var (
	attachmentTokenPattern = regexp.MustCompile(`ATTACHMENTS?:\s*(/\S+)`)
	strippedMultiSpaceRE   = regexp.MustCompile(`[ \t]{2,}`)
	strippedMultiNewlineRE = regexp.MustCompile(`\n{3,}`)
)

// hasAttachmentToken reports whether content contains at least one attachment
// delivery token in any accepted spelling.
func hasAttachmentToken(content string) bool {
	return attachmentTokenPattern.MatchString(content)
}

// collapseStrippedWhitespace tidies text left behind by removed ATTACHMENT tokens
// without reflowing the model's own paragraphs.
func collapseStrippedWhitespace(content string) string {
	collapsed := strippedMultiSpaceRE.ReplaceAllString(content, " ")
	collapsed = strippedMultiNewlineRE.ReplaceAllString(collapsed, "\n\n")
	return strings.TrimSpace(collapsed)
}

// trimTokenPunctuation strips sentence punctuation a model may append directly
// after a path (for example a trailing period). Managed cache names never end
// in these characters, so trimming cannot alias a different cached file.
func trimTokenPunctuation(path string) string {
	return strings.TrimRight(path, `.,;:!?)]}'"`)
}

// stripAttachmentTokens removes delivery directives from text without
// resolving them. Visible-text comparisons such as reply quote dedupe use it
// when stored assistant text retains a resolved directive.
func stripAttachmentTokens(content string) string {
	if !hasAttachmentToken(content) {
		return content
	}
	return collapseStrippedWhitespace(attachmentTokenPattern.ReplaceAllString(content, ""))
}

// resolveResponseAttachments extracts ATTACHMENT:/absolute/path
// tokens from final model text, resolves each against the sender's unexpired
// managed image and media caches first, then against raw absolute paths
// inside the profile working directory, and returns stripped text plus
// deliverable attachments. Tokens are delivery directives, not visible message
// content: they are stripped from response text, while callers may persist the
// raw assistant text when at least one attachment resolves so later model turns
// keep a successful delivery example. History replay never re-resolves tokens.
//
// Cache resolution is confined by imagecache.Resolve to regular, private,
// unexpired cache files owned by senderID. The CWD fallback resolves raw
// absolute paths under the file groups (protected names sealed, managed
// cache via the cache resolver) with symlink, secret, and size enforcement:
// each path is opened once, then validated as media first
// (still-image signature with matching extension, or GIF/video/audio via
// content sniffing with an extension map) with a fallback to generic file
// delivery via content sniffing with an extension fallback. Paths resolving
// nowhere fail closed and are stripped text-only. The text-only API gateway
// strips tokens without attaching. Combined tool plus attachment payloads stay
// within media.ValidateOutputAttachments; overflow and filename collisions
// are dropped. Dedupe is shared by absolute path in textual order.
func (a *Agent) resolveResponseAttachments(ctx context.Context, log *config.Logger, gateway, senderID, content string, existing []media.OutputAttachment) (string, []media.OutputAttachment) {
	matches := attachmentTokenPattern.FindAllStringSubmatchIndex(content, -1)
	ordered := make([][]string, 0, len(matches))
	var strippedContent strings.Builder
	last := 0
	for _, idx := range matches {
		strippedContent.WriteString(content[last:idx[0]])
		ordered = append(ordered, []string{content[idx[0]:idx[1]], content[idx[2]:idx[3]]})
		last = idx[1]
	}
	strippedContent.WriteString(content[last:])
	stripped := collapseStrippedWhitespace(strippedContent.String())
	if len(ordered) == 0 || gateway == "openai" || (a.imageCache == nil && a.mediaCache == nil && strings.TrimSpace(a.workspaceRoot) == "") {
		return stripped, nil
	}
	seen := make(map[string]bool, len(ordered))
	var attached []media.OutputAttachment
	dropped := 0
	for _, match := range ordered {
		path := trimTokenPunctuation(match[1])
		if seen[path] {
			continue
		}
		seen[path] = true
		var data []byte
		var mimeType string
		if a.imageCache != nil {
			data, mimeType, _ = a.imageCache.Resolve(ctx, senderID, path)
		}
		if data == nil && a.mediaCache != nil {
			data, mimeType, _ = a.mediaCache.Resolve(ctx, senderID, path)
		}
		if data == nil && strings.TrimSpace(a.workspaceRoot) != "" {
			data, mimeType, _ = a.resolveCWDAttachment(ctx, path)
		}
		if data == nil {
			dropped++
			continue
		}
		candidate := media.OutputAttachment{Filename: filepath.Base(path), MIMEType: mimeType, Data: data}
		combined := make([]media.OutputAttachment, 0, len(existing)+len(attached)+1)
		combined = append(combined, existing...)
		combined = append(combined, attached...)
		combined = append(combined, candidate)
		if err := media.ValidateOutputAttachments(combined); err != nil {
			dropped++
			continue
		}
		attached = append(attached, candidate)
	}
	if log != nil {
		log.Debug("agent.response.media", "resolved delivery tokens from model response", config.F("attached_count", len(attached)), config.F("dropped_count", dropped))
	}
	return stripped, attached
}

// resolveCWDAttachment reads a regular file at an absolute path for
// ATTACHMENT: delivery. Managed cache paths must go through
// the image or media cache resolvers (which enforce ownership and expiry);
// this fallback denies cache siblings except cache/scratch so expiry
// semantics are preserved, and denies protected names through the shared file
// groups. Everything else resolves under the same-trust model: system and
// agent paths (including outside the workspace) may attach. Media-looking
// files keep their media MIME via validateCWDMedia; everything else falls
// back to generic file sniffing, defaulting to application/octet-stream.
func (a *Agent) resolveCWDAttachment(ctx context.Context, path string) ([]byte, string, error) {
	data, resolved, err := a.openCWDRegularFile(ctx, path)
	if err != nil {
		return nil, "", err
	}
	if mimeType, err := validateCWDMedia(data, resolved); err == nil {
		return data, mimeType, nil
	} else if !errors.Is(err, errAttachmentMediaType) && !errors.Is(err, errAttachmentImageType) {
		return nil, "", err
	}
	mimeType, err := sniffCWDFileMIME(data, resolved)
	if err != nil {
		return nil, "", err
	}
	return data, mimeType, nil
}

// openCWDRegularFile securely opens a regular file under the same-trust
// model shared by attachment delivery. It denies protected names and
// managed cache paths (except cache/scratch) before and after symlink
// resolution, opens with O_NOFOLLOW, and returns at most
// MaxOutputAttachmentBytes+1 bytes for caller size checks.
func (a *Agent) openCWDRegularFile(ctx context.Context, path string) ([]byte, string, error) {
	root := strings.TrimSpace(a.workspaceRoot)
	if root == "" {
		return nil, "", errAttachmentNoWorkspace
	}
	if !filepath.IsAbs(path) {
		return nil, "", errAttachmentOutsideWorkspace
	}
	clean := filepath.Clean(path)
	if workspace.Classify(clean, root) == workspace.GroupProtected {
		return nil, "", errAttachmentDeniedPath
	}
	if inManagedCache(clean, root) {
		return nil, "", errAttachmentDeniedPath
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return nil, "", errAttachmentOutsideWorkspace
	}
	resolved = filepath.Clean(resolved)
	if workspace.Classify(resolved, root) == workspace.GroupProtected {
		return nil, "", errAttachmentDeniedPath
	}
	if inManagedCache(resolved, root) {
		return nil, "", errAttachmentDeniedPath
	}
	if info, err := os.Lstat(resolved); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, "", errAttachmentOutsideWorkspace
	}
	fd, err := unix.Open(resolved, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", errAttachmentOutsideWorkspace
	}
	f := os.NewFile(uintptr(fd), resolved)
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, "", errAttachmentOutsideWorkspace
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > media.MaxOutputAttachmentBytes {
		f.Close()
		if info.Size() == 0 || info.Size() > media.MaxOutputAttachmentBytes {
			return nil, "", errAttachmentFileBounds
		}
		return nil, "", errAttachmentOutsideWorkspace
	}
	if err := ctx.Err(); err != nil {
		f.Close()
		return nil, "", err
	}
	data, err := readLimited(f, media.MaxOutputAttachmentBytes+1)
	f.Close()
	if err != nil {
		return nil, "", errAttachmentOutsideWorkspace
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	return data, resolved, nil
}

// inManagedCache reports workspace cache paths that must resolve through the
// managed image cache (ownership and expiry) instead of the raw CWD
// fallback. cache/scratch stays readable so model-produced temp images can
// attach.
func inManagedCache(abs, root string) bool {
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	return len(parts) > 0 && parts[0] == "cache" &&
		rel != "cache" && rel != "cache/scratch" && !strings.HasPrefix(rel, "cache/scratch"+string(filepath.Separator))
}

// readLimited reads f up to limit bytes; callers size-check before trusting.
func readLimited(f *os.File, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, err
	}
	return data, nil
}

// validateCWDImage enforces the managed-cache image bounds (8 MiB, valid
// still-image signature, dimensions within 8192) and requires the file
// extension to match the detected content, case-insensitively.
func validateCWDImage(data []byte, path string) (string, error) {
	if len(data) == 0 || len(data) > media.MaxOutputAttachmentBytes {
		return "", errAttachmentImageBounds
	}
	mimeType := http.DetectContentType(data)
	ext := ""
	switch mimeType {
	case "image/png":
		ext = ".png"
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	default:
		return "", errAttachmentImageType
	}
	fileExt := strings.ToLower(filepath.Ext(path))
	if fileExt == ".jpeg" {
		fileExt = ".jpg"
	}
	if fileExt != ext {
		return "", errAttachmentImageType
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 8192 || cfg.Height > 8192 {
		return "", errAttachmentImageType
	}
	var wantFormat string
	switch ext {
	case ".png":
		wantFormat = "png"
	case ".jpg":
		wantFormat = "jpeg"
	case ".gif":
		wantFormat = "gif"
	case ".webp":
		wantFormat = "webp"
	default:
		return "", errAttachmentImageType
	}
	if format != wantFormat {
		return "", errAttachmentImageType
	}
	return mimeType, nil
}

// validateCWDMedia accepts any deliverable media type: still images keep the
// strict signature/extension/dimension gate, while GIF/video/audio use content
// sniffing with a deterministic extension map (audio sniffing is unreliable).
// A sniffed media class must agree with the extension class.
func validateCWDMedia(data []byte, path string) (string, error) {
	if len(data) == 0 || len(data) > media.MaxOutputAttachmentBytes {
		return "", errAttachmentMediaBounds
	}
	sniffed := http.DetectContentType(data)
	switch sniffed {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return validateCWDImage(data, path)
	}
	byExt, ok := media.OutputMediaMIME(path)
	if !ok {
		return "", errAttachmentMediaType
	}
	class := mediaClass(byExt)
	sniffedClass := mediaClass(sniffed)
	if class == "image" {
		// Images must sniff as an image; an extension alone never suffices.
		if sniffedClass != "image" {
			return "", errAttachmentMediaType
		}
		return byExt, nil
	}
	// Video/audio sniffing is unreliable (mp3 without ID3, mkv), so a generic
	// sniff trusts the extension while a recognized class must agree.
	if sniffedClass != "" && sniffedClass != class {
		return "", errAttachmentMediaType
	}
	return byExt, nil
}

func mediaClass(mimeType string) string {
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return "image"
	case strings.HasPrefix(mimeType, "video/"):
		return "video"
	case strings.HasPrefix(mimeType, "audio/"):
		return "audio"
	default:
		return ""
	}
}

// sniffCWDFileMIME returns a transport-valid MIME type for generic attachment
// delivery. Content sniffing wins; when it is generic (octet-stream or
// text/plain) an extension lookup refines it. The result always parses as
// type/subtype, defaulting to application/octet-stream.
func sniffCWDFileMIME(data []byte, path string) (string, error) {
	if len(data) == 0 || len(data) > media.MaxOutputAttachmentBytes {
		return "", errAttachmentFileBounds
	}
	sniffed := http.DetectContentType(data)
	if sniffed == "application/octet-stream" || strings.HasPrefix(sniffed, "text/plain") {
		if ext := strings.ToLower(strings.TrimSpace(filepath.Ext(path))); ext != "" {
			if byExt := strings.TrimSpace(mime.TypeByExtension(ext)); byExt != "" {
				if mt, _, err := mime.ParseMediaType(byExt); err == nil && strings.Contains(mt, "/") {
					sniffed = byExt
				}
			}
		}
	}
	if mt, _, err := mime.ParseMediaType(strings.TrimSpace(sniffed)); err != nil || !strings.Contains(mt, "/") {
		return "application/octet-stream", nil
	}
	return strings.TrimSpace(sniffed), nil
}
