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
	kept, err = s.AddModelFavorite(ctx, "alice", "openrouter", "gpt-5.2")
	if err != nil || len(kept) != 2 {
		t.Fatalf("add second = %+v err=%v", kept, err)
	}
	got, err = s.ModelFavorites(ctx, "alice")
	if err != nil || len(got) != 2 {
		t.Fatalf("list = %+v err=%v", got, err)
	}
	if got[0].Provider != "openrouter" || got[0].Model != "gpt-5.2" || got[1].Provider != "anthropic" {
		t.Fatalf("order = %+v", got)
	}
	kept, err = s.RemoveModelFavorite(ctx, "alice", "openrouter", "gpt-5.2")
	if err != nil || len(kept) != 1 || kept[0].Provider != "anthropic" {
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
	// Re-adding an existing entry moves it to front without growing.
	kept, err := s.AddModelFavorite(ctx, "alice", "example", "model-a")
	if err != nil || len(kept) != 5 || kept[0].Model != "model-a" {
		t.Fatalf("dedupe = %+v err=%v", kept, err)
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
	if err != nil || len(got) != 1 || got[0].Provider != "example" {
		t.Fatalf("normalized = %+v err=%v", got, err)
	}
	if _, err := s.AddModelFavorite(ctx, "alice", "", "model-a"); err == nil {
		t.Fatal("empty provider accepted")
	}
	if _, err := s.AddModelFavorite(ctx, "alice", "example", strings.Repeat("m", 300)); err == nil {
		t.Fatal("oversize model accepted")
	}
}
