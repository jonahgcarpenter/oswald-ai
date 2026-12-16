package model

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
)

type fakeFavs struct {
	favorites []memory.ModelFavorite
	listErr   error
	addErr    error
	removeErr error
}

func (f *fakeFavs) ModelFavorites(context.Context, string) ([]memory.ModelFavorite, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]memory.ModelFavorite(nil), f.favorites...), nil
}

func (f *fakeFavs) AddModelFavorite(_ context.Context, _, provider, model string) ([]memory.ModelFavorite, error) {
	if f.addErr != nil {
		return nil, f.addErr
	}
	for i, fav := range f.favorites {
		if fav.Provider == provider && fav.Model == model {
			// Re-add keeps the stable ID, moves the entry to the front.
			kept := append([]memory.ModelFavorite{{ID: fav.ID, Provider: provider, Model: model}}, append(f.favorites[:i:i], f.favorites[i+1:]...)...)
			f.favorites = kept
			return append([]memory.ModelFavorite(nil), f.favorites...), nil
		}
	}
	if len(f.favorites) >= 5 {
		return nil, errors.New("full")
	}
	next := 1
	for _, fav := range f.favorites {
		if fav.ID >= next {
			next = fav.ID + 1
		}
	}
	f.favorites = append([]memory.ModelFavorite{{ID: next, Provider: provider, Model: model}}, f.favorites...)
	return append([]memory.ModelFavorite(nil), f.favorites...), nil
}

func (f *fakeFavs) RemoveModelFavorite(_ context.Context, _, provider, model string) ([]memory.ModelFavorite, error) {
	if f.removeErr != nil {
		return nil, f.removeErr
	}
	kept := f.favorites[:0]
	for _, fav := range f.favorites {
		if fav.Provider == provider && fav.Model == model {
			continue
		}
		kept = append(kept, fav)
	}
	f.favorites = kept
	return append([]memory.ModelFavorite(nil), f.favorites...), nil
}

func favRouter() *fakeRouter {
	return &fakeRouter{
		target:    agent.Target{Provider: "example", Model: "model-a"},
		providers: []string{"example", "anthropic"},
		statuses:  []agent.ProviderStatus{{Name: "example", Available: true, ModelCount: 2}},
	}
}

func TestShowRendersFavoritesSection(t *testing.T) {
	router := favRouter()
	favs := &fakeFavs{favorites: []memory.ModelFavorite{{ID: 3, Provider: "anthropic", Model: "opus-4-5"}, {ID: 7, Provider: "example", Model: "model-a"}}}
	result, err := NewWithFavorites(router, &fakePins{}, &fakeDefaults{}, favs).Execute(context.Background(), testRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := "Current: example/model-a\n" +
		"Favorites:\n" +
		"  3. opus-4-5 (anthropic)\n" +
		"  7. model-a (example)\n" +
		"Providers:\n" +
		"  example — 2 models\n" +
		"Use /model <number> or /model <provider>/<model> to set. Use /model fav add <provider>/<model> to save a favorite (max 5)."
	if result.Text != want {
		t.Fatalf("text = %q, want %q", result.Text, want)
	}
}

func TestShowOmitsFavoritesWhenEmpty(t *testing.T) {
	router := favRouter()
	result, err := NewWithFavorites(router, &fakePins{}, &fakeDefaults{}, &fakeFavs{}).Execute(context.Background(), testRequest())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(result.Text, "Favorites:") {
		t.Fatalf("empty favorites rendered: %q", result.Text)
	}
	if !strings.Contains(result.Text, "max 5") {
		t.Fatalf("missing fav hint: %q", result.Text)
	}
}

func TestSetNumberPinsFavorite(t *testing.T) {
	router := favRouter()
	pins := &fakePins{}
	favs := &fakeFavs{favorites: []memory.ModelFavorite{{ID: 2, Provider: "anthropic", Model: "opus-4-5"}}}
	result, err := NewWithFavorites(router, pins, &fakeDefaults{}, favs).Execute(context.Background(), testRequest("2"))
	if err != nil {
		t.Fatal(err)
	}
	if pins.setCalls != 1 || pins.gotProvider != "anthropic" || pins.gotModel != "opus-4-5" {
		t.Fatalf("pin = calls=%d %q/%q", pins.setCalls, pins.gotProvider, pins.gotModel)
	}
	if !strings.HasPrefix(result.Text, "Model set to anthropic/opus-4-5") {
		t.Fatalf("text = %q", result.Text)
	}
}

func TestSetNumberOutOfRange(t *testing.T) {
	router := favRouter()
	pins := &fakePins{}
	favs := &fakeFavs{favorites: []memory.ModelFavorite{{ID: 1, Provider: "anthropic", Model: "opus-4-5"}}}
	for _, arg := range []string{"0", "2", "9"} {
		result, err := NewWithFavorites(router, pins, &fakeDefaults{}, favs).Execute(context.Background(), testRequest(arg))
		if err != nil {
			t.Fatal(err)
		}
		if result.Outcome.Status != "rejected" || pins.setCalls != 0 {
			t.Fatalf("arg %q: outcome=%+v calls=%d", arg, result.Outcome, pins.setCalls)
		}
	}
}

func TestFavAddRemoveList(t *testing.T) {
	router := favRouter()
	favs := &fakeFavs{}
	h := NewWithFavorites(router, &fakePins{}, &fakeDefaults{}, favs)
	result, err := h.Execute(context.Background(), testRequest("fav", "add", "anthropic/opus-4-5"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "Saved favorite anthropic/opus-4-5 (1 of 5)." || !result.Outcome.IsChanged {
		t.Fatalf("add = %+v", result)
	}
	result, err = h.Execute(context.Background(), testRequest("fav", "list"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "Favorites:\n  1. opus-4-5 (anthropic)" {
		t.Fatalf("list = %q", result.Text)
	}
	result, err = h.Execute(context.Background(), testRequest("fav", "remove", "anthropic/opus-4-5"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "Removed favorite anthropic/opus-4-5." {
		t.Fatalf("remove = %+v", result)
	}
	result, err = h.Execute(context.Background(), testRequest("fav", "list"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "(no favorites)" {
		t.Fatalf("empty list = %q", result.Text)
	}
}

func TestFavAddFullAndUnknown(t *testing.T) {
	router := favRouter()
	favs := &fakeFavs{favorites: []memory.ModelFavorite{
		{ID: 1, Provider: "example", Model: "m1"}, {ID: 2, Provider: "example", Model: "m2"}, {ID: 3, Provider: "example", Model: "m3"},
		{ID: 4, Provider: "example", Model: "m4"}, {ID: 5, Provider: "example", Model: "m5"},
	}}
	h := NewWithFavorites(router, &fakePins{}, &fakeDefaults{}, favs)
	result, err := h.Execute(context.Background(), testRequest("fav", "add", "example/m6"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome.Status != "rejected" || !strings.Contains(result.Text, "full (5)") {
		t.Fatalf("full = %+v", result)
	}
	result, err = h.Execute(context.Background(), testRequest("fav", "add", "bogus/m"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome.ReasonCode != "unknown_provider" {
		t.Fatalf("unknown = %+v", result)
	}
	result, err = h.Execute(context.Background(), testRequest("fav", "remove", "example/ghost"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome.ReasonCode != "not_found" {
		t.Fatalf("missing = %+v", result)
	}
}

func TestFavRemoveByNumber(t *testing.T) {
	router := favRouter()
	favs := &fakeFavs{favorites: []memory.ModelFavorite{{ID: 1, Provider: "anthropic", Model: "opus-4-5"}}}
	h := NewWithFavorites(router, &fakePins{}, &fakeDefaults{}, favs)
	result, err := h.Execute(context.Background(), testRequest("fav", "remove", "1"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "Removed favorite anthropic/opus-4-5." || len(favs.favorites) != 0 {
		t.Fatalf("remove by number = %+v favs=%+v", result, favs.favorites)
	}
}
