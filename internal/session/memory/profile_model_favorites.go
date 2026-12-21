package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

const (
	modelFavoritesKey        = "oswald:v1:model_favorites"
	modelFavoritesValueLimit = 4096
	modelFavoritesVersion    = 2
	maxModelFavorites        = 5
)

var errModelFavoritesValue = config.NewCodedError("session_model_favorites_value", "state_meta model favorites value is invalid")

// ModelFavorite is one pinned provider/model pair. ID is a stable per-profile
// identifier while the entry exists; re-adding an existing pair keeps its ID,
// while removed slots may be reused by later additions. /model <number> always
// resolves the current entry with that ID.
type ModelFavorite struct {
	ID       int    `json:"id"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// modelFavoritesDoc is the versioned state_meta document for profile favorites.
// Version 1 documents are not read (no migration); they are replaced by a
// fresh version 2 document on the next write.
type modelFavoritesDoc struct {
	Version   int             `json:"version"`
	NextID    int             `json:"next_id"`
	Favorites []ModelFavorite `json:"favorites"`
}

func decodeModelFavorites(encoded string) (modelFavoritesDoc, error) {
	var doc modelFavoritesDoc
	if len(encoded) > modelFavoritesValueLimit {
		return doc, errModelFavoritesValue
	}
	var required struct {
		Version   *int            `json:"version"`
		NextID    *int            `json:"next_id"`
		Favorites []ModelFavorite `json:"favorites"`
	}
	decoder := json.NewDecoder(strings.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&required); err != nil {
		return doc, errModelFavoritesValue
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return doc, errModelFavoritesValue
	}
	if required.Version == nil || *required.Version != modelFavoritesVersion {
		return doc, errModelFavoritesValue
	}
	if required.Favorites == nil {
		required.Favorites = []ModelFavorite{}
	}
	if len(required.Favorites) > maxModelFavorites {
		return doc, errModelFavoritesValue
	}
	if required.NextID == nil || *required.NextID < 1 {
		return doc, errModelFavoritesValue
	}
	seenIDs := make(map[int]bool, len(required.Favorites))
	seen := make(map[string]bool, len(required.Favorites))
	for _, fav := range required.Favorites {
		if !validSessionModelField(fav.Provider) || !validSessionModelField(fav.Model) {
			return doc, errModelFavoritesValue
		}
		if fav.ID < 1 || fav.ID >= *required.NextID {
			return doc, errModelFavoritesValue
		}
		if seenIDs[fav.ID] {
			return doc, errModelFavoritesValue
		}
		seenIDs[fav.ID] = true
		key := fav.Provider + "\x00" + fav.Model
		if seen[key] {
			return doc, errModelFavoritesValue
		}
		seen[key] = true
	}
	sort.Slice(required.Favorites, func(i, j int) bool { return required.Favorites[i].ID < required.Favorites[j].ID })
	doc = modelFavoritesDoc{Version: *required.Version, NextID: *required.NextID, Favorites: required.Favorites}
	return doc, nil
}

func encodeModelFavorites(doc modelFavoritesDoc) (string, error) {
	doc.Version = modelFavoritesVersion
	sort.Slice(doc.Favorites, func(i, j int) bool { return doc.Favorites[i].ID < doc.Favorites[j].ID })
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	if len(encoded) > modelFavoritesValueLimit {
		return "", errModelPinLimit
	}
	return string(encoded), nil
}

// saveFavoritesDoc persists the favorites document, stamping the version.
func (s *ProfileStore) saveFavoritesDoc(ctx context.Context, doc modelFavoritesDoc) ([]ModelFavorite, error) {
	encoded, err := encodeModelFavorites(doc)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT INTO state_meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, modelFavoritesKey, encoded); err != nil {
		return nil, err
	}
	return doc.Favorites, nil
}

// loadFavoritesDoc reads the raw favorites document. A missing row reads as an
// empty version 2 document with NextID 1. A legacy version 1 row reads the
// same way so the next write replaces it with a fresh v2 document (no
// migration — v1 entries are dropped). Any other invalid row fails closed.
func (s *ProfileStore) loadFavoritesDoc(ctx context.Context, owner string) (modelFavoritesDoc, error) {
	empty := modelFavoritesDoc{Version: modelFavoritesVersion, NextID: 1, Favorites: []ModelFavorite{}}
	var encoded sql.NullString
	err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key=?`, modelFavoritesKey).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	if !encoded.Valid {
		return empty, errModelFavoritesValue
	}
	doc, err := decodeModelFavorites(encoded.String)
	if err == nil {
		return doc, nil
	}
	// Only a legacy v1 document is safe to discard; corrupt rows fail closed.
	var probe struct {
		Version *int `json:"version"`
	}
	if jerr := json.Unmarshal([]byte(encoded.String), &probe); jerr == nil && probe.Version != nil && *probe.Version == 1 {
		return empty, nil
	}
	return empty, err
}

// ModelFavorites returns the profile's favorite models in ascending ID order.
// Absent rows read as empty, never an error; corrupt or legacy (v1) rows fail
// closed with errModelFavoritesValue. Stored rows are sorted on read without
// rewriting operator data.
func (s *ProfileStore) ModelFavorites(ctx context.Context, owner string) ([]ModelFavorite, error) {
	if owner != s.profile {
		return nil, errUsageScope
	}
	var encoded sql.NullString
	err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key=?`, modelFavoritesKey).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return []ModelFavorite{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !encoded.Valid {
		return nil, errModelFavoritesValue
	}
	doc, err := decodeModelFavorites(encoded.String)
	if err != nil {
		return nil, err
	}
	return doc.Favorites, nil
}

// AddModelFavorite saves a favorite, deduping exact matches (re-add keeps the
// existing ID). New entries reuse the lowest positive unused ID; NextID stays
// the high-water mark so existing v2 documents keep decoding. The list caps at
// maxModelFavorites; beyond that the add is rejected. A legacy v1 row is
// replaced outright by a fresh v2 document — its prior entries do not carry
// over and its list position offers no ID mapping.
func (s *ProfileStore) AddModelFavorite(ctx context.Context, owner, provider, model string) ([]ModelFavorite, error) {
	if owner != s.profile {
		return nil, errUsageScope
	}
	provider = strings.TrimPrefix(strings.TrimSpace(provider), "custom:")
	model = strings.TrimSpace(model)
	if !validSessionModelField(provider) {
		return nil, errModelProvider
	}
	if !validSessionModelField(model) {
		return nil, errModelName
	}
	doc, err := s.loadFavoritesDoc(ctx, owner)
	if err != nil {
		return nil, err
	}
	var existingID int
	kept := make([]ModelFavorite, 0, len(doc.Favorites)+1)
	for _, fav := range doc.Favorites {
		if fav.Provider == provider && fav.Model == model {
			existingID = fav.ID
			continue
		}
		kept = append(kept, fav)
	}
	if existingID == 0 {
		if len(kept) >= maxModelFavorites {
			return nil, errModelPinLimit
		}
		used := make(map[int]bool, len(kept))
		for _, fav := range kept {
			used[fav.ID] = true
		}
		existingID = 1
		for used[existingID] {
			existingID++
		}
		if existingID >= doc.NextID {
			doc.NextID = existingID + 1
		}
	}
	kept = append(kept, ModelFavorite{ID: existingID, Provider: provider, Model: model})
	sort.Slice(kept, func(i, j int) bool { return kept[i].ID < kept[j].ID })
	doc.Favorites = kept
	return s.saveFavoritesDoc(ctx, doc)
}

// RemoveModelFavorite deletes one exact favorite pair. Removing a missing
// pair is a no-op returning the unchanged list. Removed IDs become available
// for reuse by later additions.
func (s *ProfileStore) RemoveModelFavorite(ctx context.Context, owner, provider, model string) ([]ModelFavorite, error) {
	if owner != s.profile {
		return nil, errUsageScope
	}
	provider = strings.TrimPrefix(strings.TrimSpace(provider), "custom:")
	model = strings.TrimSpace(model)
	doc, err := s.loadFavoritesDoc(ctx, owner)
	if err != nil {
		return nil, err
	}
	kept := make([]ModelFavorite, 0, len(doc.Favorites))
	removed := false
	for _, fav := range doc.Favorites {
		if fav.Provider == provider && fav.Model == model {
			removed = true
			continue
		}
		kept = append(kept, fav)
	}
	if !removed {
		return kept, nil
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].ID < kept[j].ID })
	doc.Favorites = kept
	return s.saveFavoritesDoc(ctx, doc)
}
