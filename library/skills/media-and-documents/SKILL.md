---
name: media-and-documents
description: Inspect media and deliver files with ATTACHMENT tokens.
version: 1.0.0
---

# Media and Documents

Load this when a message includes an attachment, the user asks to inspect or
create an image/video/document, or you need to send a file back. Inbound
attachments arrive as bounded private cache paths in the prompt; caches expire
after 24h and are never reconstructed from SQLite.

## Choose the right tool

| Input/task | Tool |
|---|---|
| Text/CSV/JSON/log/Markdown, `.docx`, `.xlsx`, `.pdf` | `read_file` (line-numbered, `offset`/`limit`; large reads return `next_offset`) |
| Still image or GIF first frame | `vision_analyze` (question; optional crop `region: [x1,y1,x2,y2]`) |
| Video | `video_analyze` (question; `frames` 1–8 or `timestamps` 1–8) |
| Create or edit an image | `image_generate` (`prompt`, `aspect_ratio`, optional `image_url` source) |
| Inbound image already attached | It is already visible; use `vision_analyze` only when you need to reload a referenced/cropped image |
| Catch-all/unknown file | `terminal` tools after reading the prompt's cache path; PDF/office extraction may already produce text via `read_file` |
| Audio | No listening/transcription tool; use `terminal` `ffprobe`/`ffmpeg` to probe/trim/transcode and report metadata only |

## Vision and video

- `vision_analyze.image_url` accepts a public HTTPS URL, an unexpired managed
  image cache path, an absolute image path inside the profile workspace, or a
  base64 data URL (PNG/JPEG/GIF/WebP). Region crops use source-image pixel
  coordinates; load the full image first to get dimensions.
- `video_analyze.source` accepts a managed media cache path, a jailed absolute
  workspace video path, or a public HTTPS video URL (no data URLs). Explicit
  `timestamps` win over `frames`. One frame attaches directly; multiple frames
  arrive as one labeled contact sheet with per-frame cache paths for
  `vision_analyze` drill-down. Motion between frames and audio are not
  perceived.

## Generating and delivering files

1. For image generation, write a complete prompt; editing affects the whole
   image and `image_url` must be a readable allowed source. Use the returned
   `ATTACHMENT:/absolute/path` only if the user wants the file delivered.
2. Generated images are **never auto-delivered**. Include
   `ATTACHMENT:/absolute/path` (or `ATTACHMENTS:`; whitespace after the colon
   is tolerated) in the final response. The runtime resolves the sender's
   unexpired image/media cache first, then raw absolute paths under the
   profile's file groups, rejecting protected files and validating media/generic
   file types.
3. Outbound limits: up to 10 files / 80 MiB total, 25 MiB per file. Tokens are
   stripped from the visible reply; resolved turns keep the assistant's raw
   token line in stored history as a future delivery example, while replay
   itself never re-delivers it. The OpenAI API strips tokens and rejects
   generated attachments (`unsupported_response`).

## Procedure

1. Read the prompt attachment note/path and identify the media type.
2. Documents: `read_file` with pagination; for PDF/office, use extracted text
   and page with `offset`; never invent content missing from extraction.
3. Images: inspect the attached/current image directly or call
   `vision_analyze` with a focused question; crop regions to zoom when needed.
4. Videos: call `video_analyze` with a question and either `frames` or
   `timestamps`; follow up on per-frame cache paths with `vision_analyze`.
5. Audio: use terminal `ffprobe`/`ffmpeg`; state that listening/transcription
   is unavailable.
6. Before final delivery, verify the absolute path exists and is readable; put
   the `ATTACHMENT:` token in the final response only (not in history-writing
   tool arguments).

## Pitfalls

- Inbound images are capped at 4 per message (JPEG/PNG/WebP/HEIC/HEIF/BMP/TIFF,
  10 MiB each); raw media is bounded by transport limits. Never resend read
  bytes or data URLs as paths.
- `read_file` refuses images (use `vision_analyze`) and refuses GIF/video/audio
  with the terminal-ffmpeg recipe.
- Do not claim to hear audio or infer motion between sampled frames.
