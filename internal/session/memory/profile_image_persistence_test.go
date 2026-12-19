package memory

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
)

func syntheticProfileImage(t *testing.T, id, imageID string, version, shade int) requestctx.InputImage {
	t.Helper()
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(shade), G: 20, B: 30, A: 255})
		}
	}
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return requestctx.InputImage{
		ID: id, ImageID: imageID, Version: version, VersionHighwater: version,
		MIMEType: "image/png", Data: base64.StdEncoding.EncodeToString(data.Bytes()),
	}
}

func TestAppendKeepsNewestFourImagesAndSkipsInvalidImageRefs(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:images"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	images := make([]requestctx.InputImage, 0, 6)
	for index := 0; index < 6; index++ {
		images = append(images, syntheticProfileImage(t, "asset-"+string(rune('a'+index)), "logical", index+1, index*10))
	}
	turn, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "images", AssistantText: "done", Images: images, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatalf("turn with excess images failed: %v", err)
	}
	if turn.SkippedImages != 2 {
		t.Fatalf("skipped images = %d, want 2", turn.SkippedImages)
	}
	var encoded string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key LIKE 'oswald:v1:turn:%'`).Scan(&encoded); err != nil {
		t.Fatal(err)
	}
	state, err := decodeProfileExchange(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Images) != 4 || state.Images[0].ID != "asset-c" || state.Images[3].ID != "asset-f" {
		t.Fatalf("stored images = %+v", state.Images)
	}
	var rows int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("transcript rows=%d err=%v", rows, err)
	}

	// Invalid image variants are skipped individually; the valid image and
	// transcript still persist.
	valid := syntheticProfileImage(t, "valid", "valid-logical", 1, 99)
	badBase64 := requestctx.InputImage{ID: "bad", ImageID: "bad-logical", Version: 1, MIMEType: "image/png", Data: "!!!"}
	missingID := syntheticProfileImage(t, "missing-id", "", 1, 10)
	oversized := syntheticProfileImage(t, "oversized", "oversized-logical", 1, 10)
	oversized.Data = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("x"), 280*1024+1))
	missingPath := requestctx.InputImage{ID: "missing-path", ImageID: "missing-logical", Version: 1, Path: "/missing/cache/image.png"}
	second, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "mixed images", AssistantText: "done", Images: []requestctx.InputImage{badBase64, valid, missingID, oversized, missingPath}, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatalf("turn with invalid images failed: %v", err)
	}
	if second.SkippedImages != 4 {
		t.Fatalf("mixed invalid skipped = %d, want 4", second.SkippedImages)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key LIKE 'oswald:v1:turn:%' ORDER BY rowid DESC LIMIT 1`).Scan(&encoded); err != nil {
		t.Fatal(err)
	}
	state, err = decodeProfileExchange(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Images) != 1 || state.Images[0].ID != "valid" {
		t.Fatalf("mixed stored images = %+v", state.Images)
	}
}

func TestAppendRecoversImageFromDataWhenPathIsStale(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:images-stale"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	image := syntheticProfileImage(t, "stale", "stale-logical", 1, 15)
	image.Path = "/missing/cache/stale.png"
	turn, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "stale image", AssistantText: "done", Images: []requestctx.InputImage{image}, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil || turn.SkippedImages != 0 {
		t.Fatalf("stale image recache failed: turn=%+v err=%v", turn, err)
	}
	if err := s.MarkSessionTurnDelivered(ctx, "alice", turn.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.SessionImages(ctx, "alice", key, session.Generation)
	if err != nil || len(loaded) != 1 || loaded[0].ID != "stale" {
		t.Fatalf("recached image unavailable: %+v err=%v", loaded, err)
	}
}

func TestAppendPersistsTranscriptWhenImageCacheCannotSave(t *testing.T) {
	s, root := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:images-cache-fail"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "cache"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cache", "media"), []byte("not-a-directory"), 0600); err != nil {
		t.Fatal(err)
	}
	image := syntheticProfileImage(t, "fail", "fail-logical", 1, 44)
	turn, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "cache down", AssistantText: "answer still saved", Images: []requestctx.InputImage{image}, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatalf("cache failure rolled back turn: %v", err)
	}
	if turn.SkippedImages != 1 {
		t.Fatalf("skipped images = %d, want 1", turn.SkippedImages)
	}
	var content string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT content FROM messages WHERE role='assistant'`).Scan(&content); err != nil || content != "answer still saved" {
		t.Fatalf("assistant transcript missing: %q err=%v", content, err)
	}
	if err := s.MarkSessionTurnDelivered(ctx, "alice", turn.ID); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.SessionImages(ctx, "alice", key, session.Generation)
	if err != nil || len(loaded) != 0 {
		t.Fatalf("failed image ref leaked: %+v err=%v", loaded, err)
	}
}

func TestBoundImagesSkipsCorruptOlderImageState(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:images-corrupt"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "first", AssistantText: "one", Images: []requestctx.InputImage{syntheticProfileImage(t, "first", "first-logical", 1, 20)}, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSessionTurnDelivered(ctx, "alice", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.SQL().ExecContext(ctx, `UPDATE state_meta SET value='{corrupt' WHERE key LIKE 'oswald:v1:turn:%'`); err != nil {
		t.Fatal(err)
	}
	second, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "second", AssistantText: "two", Images: []requestctx.InputImage{syntheticProfileImage(t, "second", "second-logical", 1, 40)}, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil || second.SkippedImages != 0 {
		t.Fatalf("corrupt older image state blocked new turn: turn=%+v err=%v", second, err)
	}
	var content string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT content FROM messages WHERE role='user' AND id>?`, second.ID).Scan(&content); err == nil {
		t.Fatalf("unexpected later row: %q", content)
	}
	var count int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id=(SELECT session_id FROM messages WHERE id=?)`, second.ID).Scan(&count); err != nil || count < 4 {
		t.Fatalf("new turn transcript rows=%d err=%v", count, err)
	}
}

func TestFitProfileExchangeMetadataDropsImagesBeforeFailing(t *testing.T) {
	state := profileExchangeState{Version: 1, UserMessageID: 1, Delivery: "pending", Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v"}}
	baseline, _, err := fitProfileExchangeStateMetadata(state, EmptyToolHistory())
	if err != nil {
		t.Fatal(err)
	}
	padding := MaxProfileExchangeMetadataBytes - len(baseline) - 20
	if padding <= 0 {
		t.Fatalf("baseline metadata too large for test setup: %d", len(baseline))
	}
	state.Pressure.Version = "v" + strings.Repeat("x", padding)
	state.Images = []profileImage{
		{ID: "one", ImageID: "logical-one", Version: 1, Path: "/cache/one.png", MIMEType: "image/png"},
		{ID: "two", ImageID: "logical-two", Version: 1, Path: "/cache/two.png", MIMEType: "image/png"},
	}
	encoded, dropped, err := fitProfileExchangeStateMetadata(state, EmptyToolHistory())
	if err != nil {
		t.Fatalf("image fallback failed: %v", err)
	}
	if dropped == 0 || len(encoded) > MaxProfileExchangeMetadataBytes {
		t.Fatalf("images dropped=%d encoded=%d", dropped, len(encoded))
	}
	decoded, err := decodeProfileExchange(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Images) != len(state.Images)-dropped {
		t.Fatalf("decoded images=%d dropped=%d", len(decoded.Images), dropped)
	}
}
