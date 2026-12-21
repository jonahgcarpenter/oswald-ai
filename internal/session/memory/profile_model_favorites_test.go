package memory

import (
	"context"
	"strings"
	"testing"
)

func TestModelFavoritesRoundTrip(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	got, err := s.ModelFavorites(ctx, "alice")
	if err != nil || len(got) != 0 {
		t.Fatalf("empty favorites = %+v err=%v", got, err)
	}
	kept, err := s.AddModelFavorite(ctx, "alice", "anthropic", "claude-opus-4-6")
	if err != nil || len(kept) != 1 {
		t.Fatalf("add = %+v err=%v", kept, err)
	}
	if kept[0].ID != 1 {
		t.Fatalf("first id = %+v", kept)
	}
	kept, err = s.AddModelFavorite(ctx, "alice", "openrouter", "gpt-5.2")
	if err != nil || len(kept) != 2 {
		t.Fatalf("add second = %+v err=%v", kept, err)
	}
	if kept[0].ID != 1 || kept[0].Provider != "anthropic" || kept[1].ID != 2 || kept[1].Provider != "openrouter" {
		t.Fatalf("ids/order = %+v", kept)
	}
	got, err = s.ModelFavorites(ctx, "alice")
	if err != nil || len(got) != 2 {
		t.Fatalf("list = %+v err=%v", got, err)
	}
	if got[0].ID != 1 || got[0].Provider != "anthropic" || got[1].ID != 2 || got[1].Provider != "openrouter" {
		t.Fatalf("order = %+v", got)
	}
	kept, err = s.RemoveModelFavorite(ctx, "alice", "openrouter", "gpt-5.2")
	if err != nil || len(kept) != 1 || kept[0].ID != 1 || kept[0].Provider != "anthropic" {
		t.Fatalf("remove = %+v err=%v", kept, err)
	}
	kept, err = s.RemoveModelFavorite(ctx, "alice", "ghost", "model")
	if err != nil || len(kept) != 1 {
		t.Fatalf("missing remove = %+v err=%v", kept, err)
	}
}

func TestModelFavoritesCapAndDedupe(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if _, err := s.AddModelFavorite(ctx, "alice", "example", "model-"+string(rune('a'+i))); err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
	}
	if _, err := s.AddModelFavorite(ctx, "alice", "example", "model-f"); err == nil {
		t.Fatal("6th favorite accepted")
	}
	// Re-adding an existing entry keeps its stable ID and ascending order.
	kept, err := s.AddModelFavorite(ctx, "alice", "example", "model-a")
	if err != nil || len(kept) != 5 || kept[0].Model != "model-a" || kept[0].ID != 1 {
		t.Fatalf("dedupe = %+v err=%v", kept, err)
	}
	for i, fav := range kept {
		if fav.ID != i+1 {
			t.Fatalf("favorites not ascending by id = %+v", kept)
		}
	}
	// Removing an entry frees its ID for the next addition.
	if _, err := s.RemoveModelFavorite(ctx, "alice", "example", "model-b"); err != nil {
		t.Fatal(err)
	}
	kept, err = s.AddModelFavorite(ctx, "alice", "example", "model-f")
	if err != nil {
		t.Fatal(err)
	}
	if kept[1].ID != 2 || kept[1].Model != "model-f" {
		t.Fatalf("free id was not reused = %+v", kept)
	}
}

func TestModelFavoritesStableIDs(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	for _, m := range []string{"model-a", "model-b", "model-c"} {
		if _, err := s.AddModelFavorite(ctx, "alice", "example", m); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.ModelFavorites(ctx, "alice")
	byModel := map[string]int{}
	for _, fav := range got {
		byModel[fav.Model] = fav.ID
	}
	// Re-add model-a: keeps ID 1 and remains first in ascending order.
	kept, err := s.AddModelFavorite(ctx, "alice", "example", "model-a")
	if err != nil {
		t.Fatal(err)
	}
	if kept[0].Model != "model-a" || kept[0].ID != byModel["model-a"] {
		t.Fatalf("re-add = %+v", kept)
	}
	// Remove model-c, add model-d: reuses the freed lowest ID.
	if _, err := s.RemoveModelFavorite(ctx, "alice", "example", "model-c"); err != nil {
		t.Fatal(err)
	}
	kept, err = s.AddModelFavorite(ctx, "alice", "example", "model-d")
	if err != nil {
		t.Fatal(err)
	}
	for _, fav := range kept {
		if fav.Model == "model-d" && fav.ID != byModel["model-c"] {
			t.Fatalf("freed id was not reused = %+v", kept)
		}
	}
	// The re-added favorite keeps its original ID after the churn.
	for _, fav := range kept {
		if fav.Model == "model-a" && fav.ID != byModel["model-a"] {
			t.Fatalf("id shifted = %+v", kept)
		}
	}
}

func TestModelFavoritesLegacyV1NotMigrated(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	v1 := `{"version":1,"favorites":[{"provider":"example","model":"model-a"}]}`
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT INTO state_meta(key,value) VALUES(?,?)`, modelFavoritesKey, v1); err != nil {
		t.Fatal(err)
	}
	// A v1 row fails closed on direct read (single user: re-add instead).
	if _, err := s.ModelFavorites(ctx, "alice"); err == nil {
		t.Fatal("v1 row silently accepted")
	}
	// The next write replaces the v1 document outright.
	kept, err := s.AddModelFavorite(ctx, "alice", "example", "model-b")
	if err != nil {
		t.Fatalf("add over v1: %v", err)
	}
	if len(kept) != 1 || kept[0].ID != 1 || kept[0].Model != "model-b" {
		t.Fatalf("v1 not replaced = %+v", kept)
	}
	got, err := s.ModelFavorites(ctx, "alice")
	if err != nil || len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("reread = %+v err=%v", got, err)
	}
}

func TestModelFavoritesCorruptFailsClosed(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT INTO state_meta(key,value) VALUES(?,?)`, modelFavoritesKey, "not-json"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ModelFavorites(ctx, "alice"); err == nil {
		t.Fatal("corrupt favorites accepted")
	}
	if _, err := s.AddModelFavorite(ctx, "alice", "example", "model-a"); err == nil {
		t.Fatal("add over corrupt accepted")
	}
}

func TestModelFavoritesScope(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	if _, err := s.ModelFavorites(ctx, "mallory"); err == nil {
		t.Fatal("cross-profile read accepted")
	}
	if _, err := s.AddModelFavorite(ctx, "alice", "custom:example", "model-a"); err != nil {
		t.Fatalf("custom prefix rejected: %v", err)
	}
	got, err := s.ModelFavorites(ctx, "alice")
	if err != nil || len(got) != 1 || got[0].Provider != "example" || got[0].ID != 1 {
		t.Fatalf("normalized = %+v err=%v", got, err)
	}
	if _, err := s.AddModelFavorite(ctx, "alice", "", "model-a"); err == nil {
		t.Fatal("empty provider accepted")
	}
	if _, err := s.AddModelFavorite(ctx, "alice", "example", strings.Repeat("m", 300)); err == nil {
		t.Fatal("oversize model accepted")
	}
}

func TestModelFavoritesReadSortsUnsortedStoredRows(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	raw := `{"version":2,"next_id":4,"favorites":[{"id":3,"provider":"example","model":"model-c"},{"id":1,"provider":"example","model":"model-a"},{"id":2,"provider":"example","model":"model-b"}]}`
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT INTO state_meta(key,value) VALUES(?,?)`, modelFavoritesKey, raw); err != nil {
		t.Fatal(err)
	}
	got, err := s.ModelFavorites(ctx, "alice")
	if err != nil || len(got) != 3 || got[0].ID != 1 || got[1].ID != 2 || got[2].ID != 3 {
		t.Fatalf("read did not sort by id = %+v err=%v", got, err)
	}
	var stored string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key=?`, modelFavoritesKey).Scan(&stored); err != nil || stored != raw {
		t.Fatalf("read rewrote stored row: %q err=%v", stored, err)
	}
}
