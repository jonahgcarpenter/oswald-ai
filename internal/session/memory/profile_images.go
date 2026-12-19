package memory

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
)

const (
	maxProfileImagesPerTurn    = 4
	maxProfileImagesPerSession = 8
	maxProfileImageIDBytes     = 512
	maxProfileImagePathBytes   = 4096
	maxProfileImageMIMEBytes   = 64
)

type profileImage struct {
	ID        string `json:"id"`
	ImageID   string `json:"image_id"`
	Version   int    `json:"version"`
	Highwater int    `json:"highwater"`
	Parent    string `json:"parent"`
	Path      string `json:"image_path"`
	MIMEType  string `json:"mime_type"`
}

type profileImageRecord struct {
	key   string
	state profileExchangeState
}

func (s *ProfileStore) imageRecords(ctx context.Context, tx *sql.Tx, id string) ([]profileImageRecord, error) {
	rows, err := tx.QueryContext(ctx, `SELECT v.key,v.value FROM messages m JOIN state_meta v ON v.key=('oswald:v1:turn:'||m.session_id||':'||m.id) WHERE m.session_id=? AND m.role='assistant' AND CASE WHEN json_valid(v.value) THEN json_array_length(v.value,'$.images') ELSE 0 END>0 ORDER BY m.id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []profileImageRecord
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		state, err := decodeProfileExchange(value)
		if err != nil {
			return nil, err
		}
		records = append(records, profileImageRecord{key, state})
	}
	return records, rows.Err()
}

// prepareProfileImages validates and prepares turn image references before the
// database transaction starts. Per-image validation/cache failures skip only
// that image; callers still persist the transcript. The newest valid images
// win the four-reference per-turn budget, returned oldest-first.
func (s *ProfileStore) prepareProfileImages(ctx context.Context, inputs []requestctx.InputImage) ([]profileImage, int) {
	skipped := 0
	selected := make([]profileImage, 0, maxProfileImagesPerTurn)
	for index := len(inputs) - 1; index >= 0; index-- {
		if len(selected) >= maxProfileImagesPerTurn {
			skipped++
			continue
		}
		image, ok := s.prepareProfileImage(ctx, inputs[index])
		if !ok {
			skipped++
			continue
		}
		selected = append(selected, image)
	}
	for left, right := 0, len(selected)-1; left < right; left, right = left+1, right-1 {
		selected[left], selected[right] = selected[right], selected[left]
	}
	return selected, skipped
}

func (s *ProfileStore) prepareProfileImage(ctx context.Context, image requestctx.InputImage) (profileImage, bool) {
	if !utf8.ValidString(image.ID) || len(image.ID) > maxProfileImageIDBytes ||
		!utf8.ValidString(image.ImageID) || image.ImageID == "" || len(image.ImageID) > 64 ||
		!utf8.ValidString(image.ParentSourceImageID) || len(image.ParentSourceImageID) > maxProfileImageIDBytes ||
		!utf8.ValidString(image.MIMEType) || len(image.MIMEType) > maxProfileImageMIMEBytes ||
		image.Version <= 0 || image.VersionHighwater < 0 {
		return profileImage{}, false
	}
	path := image.Path
	if path != "" && utf8.ValidString(path) && len(path) <= maxProfileImagePathBytes {
		if _, _, err := s.cache.Resolve(ctx, s.profile, path); err == nil {
			return profileImage{
				ID: image.ID, ImageID: image.ImageID, Version: image.Version, Highwater: image.VersionHighwater,
				Parent: image.ParentSourceImageID, Path: path, MIMEType: image.MIMEType,
			}, true
		}
	}
	if strings.TrimSpace(image.Data) == "" {
		return profileImage{}, false
	}
	data, err := base64.StdEncoding.DecodeString(image.Data)
	if err != nil || len(data) == 0 || len(data) > media.MaxNormalizedImageBytes {
		return profileImage{}, false
	}
	saved, err := s.cache.Save(ctx, s.profile, data, image.MIMEType)
	if err != nil || !utf8.ValidString(saved) || len(saved) > maxProfileImagePathBytes {
		return profileImage{}, false
	}
	return profileImage{
		ID: image.ID, ImageID: image.ImageID, Version: image.Version, Highwater: image.VersionHighwater,
		Parent: image.ParentSourceImageID, Path: saved, MIMEType: image.MIMEType,
	}, true
}

func (s *ProfileStore) boundImages(ctx context.Context, tx *sql.Tx, id string) error {
	rows, err := tx.QueryContext(ctx, `SELECT v.key,v.value FROM messages m JOIN state_meta v ON v.key=('oswald:v1:turn:'||m.session_id||':'||m.id) WHERE m.session_id=? AND m.role='assistant' AND CASE WHEN json_valid(v.value) THEN json_array_length(v.value,'$.images') ELSE 0 END>0 ORDER BY m.id DESC`, id)
	if err != nil {
		return err
	}
	var records []profileImageRecord
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			rows.Close()
			return err
		}
		state, err := decodeProfileExchange(value)
		if err != nil {
			// Best-effort retention pruning must not block a new turn when an
			// older turn carries an unreadable image state record.
			continue
		}
		records = append(records, profileImageRecord{key, state})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	remaining := maxProfileImagesPerSession
	for _, record := range records {
		keep := len(record.state.Images)
		if keep > remaining {
			keep = remaining
		}
		remaining -= keep
		if keep != len(record.state.Images) {
			record.state.Images = record.state.Images[len(record.state.Images)-keep:]
			encoded, err := json.Marshal(record.state)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE state_meta SET value=? WHERE key=?`, string(encoded), record.key); err != nil {
				return err
			}
		}
	}
	return nil
}

// SessionImages loads at most eight delivered image references. Missing or
// expired cache files are unavailable; SQLite no longer reconstructs image bytes.
func (s *ProfileStore) SessionImages(ctx context.Context, owner, key string, generation int) ([]requestctx.InputImage, error) {
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id, err := s.activeSession(ctx, tx, owner, key, generation)
	if err != nil {
		return nil, err
	}
	records, err := s.imageRecords(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	highwater := map[string]int{}
	for _, record := range records {
		for _, image := range record.state.Images {
			if image.Highwater > highwater[image.ImageID] {
				highwater[image.ImageID] = image.Highwater
			}
		}
	}
	var images []requestctx.InputImage
	for _, record := range records {
		if record.state.Delivery != "delivered" {
			continue
		}
		for index := len(record.state.Images) - 1; index >= 0; index-- {
			image := record.state.Images[index]
			data, mime, err := s.cache.Resolve(ctx, owner, image.Path)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			normalized, err := media.NormalizeInputImageFromBytes(nil, mime, data, "session-image")
			if err != nil {
				continue
			}
			images = append(images, requestctx.InputImage{ID: image.ID, Path: image.Path, Source: "generated", ImageID: image.ImageID, Version: image.Version, VersionHighwater: highwater[image.ImageID], ParentSourceImageID: image.Parent, MIMEType: normalized.Image.MimeType, Data: normalized.Image.Data})
		}
	}
	return images, tx.Commit()
}

// ReserveImageVersion advances the high-water on retained assets under the
// active generation fence. For a new image, the request keeps its initial counter
// until its first selected asset is persisted; foreground work is serialized.
func (s *ProfileStore) ReserveImageVersion(ctx context.Context, owner, key string, generation int, imageID string, minimum int) (int, error) {
	if imageID == "" || len(imageID) > 64 || minimum < 0 || minimum == int(^uint(0)>>1) {
		return 0, errImageVersion
	}
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id, err := s.activeSession(ctx, tx, owner, key, generation)
	if err != nil {
		return 0, err
	}
	records, err := s.imageRecords(ctx, tx, id)
	if err != nil {
		return 0, err
	}
	maximum := minimum
	for _, record := range records {
		for _, image := range record.state.Images {
			if image.ImageID == imageID && image.Highwater > maximum {
				maximum = image.Highwater
			}
		}
	}
	if maximum == int(^uint(0)>>1) {
		return 0, errImageExhausted
	}
	maximum++
	for _, record := range records {
		changed := false
		for index := range record.state.Images {
			if record.state.Images[index].ImageID == imageID {
				record.state.Images[index].Highwater = maximum
				changed = true
			}
		}
		if changed {
			encoded, err := json.Marshal(record.state)
			if err != nil {
				return 0, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE state_meta SET value=? WHERE key=?`, string(encoded), record.key); err != nil {
				return 0, err
			}
		}
	}
	return maximum, tx.Commit()
}
