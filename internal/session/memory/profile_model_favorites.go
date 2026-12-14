package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

const (
	modelFavoritesKey        = "oswald:v1:model_favorites"
	modelFavoritesValueLimit = 4096
	modelFavoritesVersion    = 1
	maxModelFavorites        = 5
)

var errModelFavoritesValue = config.NewCodedError("session_model_favorites_value", "state_meta model favorites value is invalid")

// ModelFavorite is one pinned provider/model pair.
type ModelFavorite struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// modelFavoritesDoc is the versioned state_meta document for profile favorites.
type modelFavoritesDoc struct {
	Version   int             `json:"version"`
	Favorites []ModelFavorite `json:"favorites"`
}

func decodeModelFavorites(encoded string) (modelFavoritesDoc, error) {
	var doc modelFavoritesDoc
	if len(encoded) > modelFavoritesValueLimit {
		return doc, errModelFavoritesValue
	}
	var required struct {
		Version   *int            `json:"version"`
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
	seen := make(map[string]bool, len(required.Favorites))
	for _, fav := range required.Favorites {
		if !validSessionModelField(fav.Provider) || !validSessionModelField(fav.Model) {
			return doc, errModelFavoritesValue
		}
		key := fav.Provider + "\x00" + fav.Model
		if seen[key] {
			return doc, errModelFavoritesValue
		}
		seen[key] = true
	}
	doc = modelFavoritesDoc{Version: *required.Version, Favorites: required.Favorites}
	return doc, nil
}

func encodeModelFavorites(favorites []ModelFavorite) (string, error) {
	encoded, err := json.Marshal(modelFavoritesDoc{Version: modelFavoritesVersion, Favorites: favorites})
	if err != nil {
		return "", err
	}
	if len(encoded) > modelFavoritesValueLimit {
		return "", errModelPinLimit
	}
	return string(encoded), nil
}

// ModelFavorites returns the profile's favorite models in stored order.
// Absent rows read as empty, never an error; corrupt rows fail closed.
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

// AddModelFavorite appends a favorite, deduping exact matches to the front.
// The list caps at maxModelFavorites; beyond that the add is rejected.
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
	favorites, err := s.ModelFavorites(ctx, owner)
	if err != nil {
		return nil, err
	}
	kept := make([]ModelFavorite, 0, len(favorites)+1)
	kept = append(kept, ModelFavorite{Provider: provider, Model: model})
	for _, fav := range favorites {
		if fav.Provider == provider && fav.Model == model {
			continue
		}
		kept = append(kept, fav)
	}
	if len(kept) > maxModelFavorites {
		return nil, errModelPinLimit
	}
	encoded, err := encodeModelFavorites(kept)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT INTO state_meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, modelFavoritesKey, encoded); err != nil {
		return nil, err
	}
	return kept, nil
}

// RemoveModelFavorite deletes one exact favorite pair. Removing a missing
// pair is a no-op returning the unchanged list.
func (s *ProfileStore) RemoveModelFavorite(ctx context.Context, owner, provider, model string) ([]ModelFavorite, error) {
	if owner != s.profile {
		return nil, errUsageScope
	}
	provider = strings.TrimPrefix(strings.TrimSpace(provider), "custom:")
	model = strings.TrimSpace(model)
	favorites, err := s.ModelFavorites(ctx, owner)
	if err != nil {
		return nil, err
	}
	kept := make([]ModelFavorite, 0, len(favorites))
	removed := false
	for _, fav := range favorites {
		if fav.Provider == provider && fav.Model == model {
			removed = true
			continue
		}
		kept = append(kept, fav)
	}
	if !removed {
		return kept, nil
	}
	encoded, err := encodeModelFavorites(kept)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT INTO state_meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, modelFavoritesKey, encoded); err != nil {
		return nil, err
	}
	return kept, nil
}
