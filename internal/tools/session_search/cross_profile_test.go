package session_search

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
)

func newPeerFixture(t *testing.T, profile string) *memory.ProfileStore {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := memory.NewProfileStore(context.Background(), root, profile, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func deliverAs(t *testing.T, store *memory.ProfileStore, user, key, userText, answer string) int64 {
	t.Helper()
	session, err := store.ResolveSessionContext(context.Background(), store.Profile(), key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := store.AppendPendingSessionTurn(context.Background(), memory.SessionTurnWrite{UserID: user, SessionID: key, Generation: session.Generation, UserText: userText, AssistantText: answer, Pressure: memory.SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkSessionTurnDelivered(context.Background(), user, turn.ID); err != nil {
		t.Fatal(err)
	}
	return turn.ID
}

func groupContext(ctx context.Context, key string, generation int, gateway, chat string) context.Context {
	return requestctx.WithMetadata(ctx, requestctx.Metadata{SessionID: key, SessionGeneration: generation, GroupGateway: gateway, GroupChatID: chat})
}

func decodeResults(t *testing.T, content string) []map[string]interface{} {
	t.Helper()
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(content), &decoded); err != nil {
		t.Fatalf("invalid JSON envelope: %v", err)
	}
	raw, _ := decoded["results"].([]interface{})
	out := make([]map[string]interface{}, 0, len(raw))
	for _, entry := range raw {
		item, _ := entry.(map[string]interface{})
		out = append(out, item)
	}
	return out
}

func decodeEnvelope(t *testing.T, content string) map[string]interface{} {
	t.Helper()
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(content), &decoded); err != nil {
		t.Fatalf("invalid JSON envelope: %v", err)
	}
	return decoded
}

func TestCrossProfileDiscoverySharesGroupOnly(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	bob := newPeerFixture(t, "bob")
	peers := map[string]*memory.ProfileStore{"alice": alice, "bob": bob}

	const groupKey = "imessage:chat123:userA"
	const peerGroupKey = "imessage:chat123:userB"
	deliverAs(t, alice, "alice", groupKey, "live opener", "noted")
	deliverAs(t, alice, "alice", "imessage:dm:userA", "campsite dm note", "noted")
	deliverAs(t, alice, "alice", "imessage:chat999:userA", "campsite other group", "noted")
	deliverAs(t, bob, "bob", peerGroupKey, "campsite friday confirmed", "acked")
	deliverAs(t, bob, "bob", "imessage:dm:userB", "campsite secret dm", "acked")
	deliverAs(t, bob, "bob", "imessage:otherchat:userB", "campsite other group", "acked")

	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "imessage", ExternalID: "userA", Assurance: identity.AssuranceBlueBubblesWebhook}
	ctx := requestctx.WithPrincipal(context.Background(), principal)
	session, err := alice.ResolveSessionContext(context.Background(), "alice", groupKey, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx = groupContext(ctx, groupKey, session.Generation, "imessage", "chat123")

	result, err := NewHandler(alice, peers)(ctx, map[string]interface{}{"query": "campsite", "limit": float64(10)})
	if err != nil {
		t.Fatal(err)
	}
	results := decodeResults(t, result.Content)
	if len(results) != 3 {
		t.Fatalf("expected owner dm + owner other group + live peer group hits, got %d: %s", len(results), result.Content)
	}
	seenScopes := map[string]bool{}
	for _, item := range results {
		profile, _ := item["profile"].(string)
		link, _ := item["link"].(string)
		if !strings.HasPrefix(link, "@session:"+profile+"/") {
			t.Fatalf("link %q does not match profile %q", link, profile)
		}
		if sender, _ := item["sender"].(string); strings.TrimSpace(sender) == "" {
			t.Fatalf("discovery hit missing sender attribution: %+v", item)
		}
		scope, _ := item["scope"].(string)
		if scope != "dm" && !strings.HasPrefix(scope, "group:") {
			t.Fatalf("discovery hit missing scope attribution: %+v", item)
		}
		seenScopes[profile+"/"+scope] = true
	}
	if !seenScopes["alice/dm"] || !seenScopes["alice/group:imessage:chat999"] || !seenScopes["bob/group:imessage:chat123"] {
		t.Fatalf("missing expected owner/peer scopes: %v", seenScopes)
	}
	for _, item := range results {
		snippet, _ := item["snippet"].(string)
		if strings.Contains(snippet, "secret dm") || strings.Contains(snippet, "bob otherchat") {
			t.Fatalf("out-of-scope peer message leaked: %+v", item)
		}
		messages, _ := item["messages"].([]interface{})
		for _, raw := range messages {
			message, _ := raw.(map[string]interface{})
			if message["profile"] != item["profile"] || strings.TrimSpace(message["sender"].(string)) == "" {
				t.Fatalf("discovery message missing attribution: %+v", message)
			}
		}
	}
}

func TestGroupReadMergesMembersWithoutProfile(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	bob := newPeerFixture(t, "bob")
	peers := map[string]*memory.ProfileStore{"alice": alice, "bob": bob}

	const groupKey = "discord:chan1:userA"
	const peerGroupKey = "discord:chan1:userB"
	deliverAs(t, bob, "bob", peerGroupKey, "group needle here", "peer answer")
	dmTurn := deliverAs(t, bob, "bob", "discord:dm:userB", "dm needle here", "peer answer")
	_ = dmTurn
	other := deliverAs(t, bob, "bob", "discord:chan2:userB", "other needle here", "peer answer")
	_ = other

	peerID, err := bob.ActiveSessionID(context.Background(), "bob", peerGroupKey, mustGeneration(t, bob, peerGroupKey))
	if err != nil || peerID == "" {
		t.Fatalf("peer session id: %v", err)
	}
	dmID, err := bob.ActiveSessionID(context.Background(), "bob", "discord:dm:userB", mustGeneration(t, bob, "discord:dm:userB"))
	if err != nil || dmID == "" {
		t.Fatalf("peer dm id: %v", err)
	}
	otherID, err := bob.ActiveSessionID(context.Background(), "bob", "discord:chan2:userB", mustGeneration(t, bob, "discord:chan2:userB"))
	if err != nil || otherID == "" {
		t.Fatalf("peer other id: %v", err)
	}

	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "userA", Assurance: identity.AssuranceDiscordGateway}
	ctx := requestctx.WithPrincipal(context.Background(), principal)
	live, err := alice.ResolveSessionContext(context.Background(), "alice", groupKey, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	deliverAs(t, alice, "alice", groupKey, "live opener", "live answer")
	ctx = groupContext(ctx, groupKey, live.Generation, "discord", "chan1")
	handler := NewHandler(alice, peers)

	// The peer slice merges without any profile argument.
	read, err := handler(ctx, map[string]interface{}{"session_id": peerID})
	if err != nil {
		t.Fatalf("peer group read rejected: %v", err)
	}
	if !strings.Contains(read.Content, "group needle here") {
		t.Fatalf("peer group read missing content: %s", read.Content)
	}
	envelope := decodeEnvelope(t, read.Content)
	if envelope["profile"] != "group" {
		t.Fatalf("group read is not labeled group: %+v", envelope)
	}
	members, _ := envelope["members"].([]interface{})
	if len(members) == 0 {
		t.Fatalf("group read lists no members: %s", read.Content)
	}
	seen := map[string]bool{}
	for _, raw := range members {
		member, _ := raw.(map[string]interface{})
		seen[member["profile"].(string)] = true
	}
	if !seen["bob"] {
		t.Fatalf("group read omits peer member: %s", read.Content)
	}
	messages, _ := envelope["messages"].([]interface{})
	if len(messages) == 0 {
		t.Fatalf("group read has no messages: %s", read.Content)
	}
	for _, raw := range messages {
		message, _ := raw.(map[string]interface{})
		if strings.TrimSpace(message["profile"].(string)) == "" || strings.TrimSpace(message["sender"].(string)) == "" {
			t.Fatalf("group message missing attribution: %+v", message)
		}
	}

	// Reading the live group id returns the same merged peer view.
	liveRead, err := handler(ctx, map[string]interface{}{"session_id": mustActiveID(t, alice, "alice", groupKey)})
	if err != nil {
		t.Fatalf("live group read rejected: %v", err)
	}
	if !strings.Contains(liveRead.Content, "group needle here") {
		t.Fatalf("live group read missing peer content: %s", liveRead.Content)
	}

	// Peer DMs, other groups, and non-group contexts stay sealed.
	for name, args := range map[string]map[string]interface{}{
		"peer dm":     {"session_id": dmID},
		"other group": {"session_id": otherID},
		"unknown":     {"session_id": "req_doesnotexist"},
	} {
		if _, err := handler(ctx, args); err == nil {
			t.Fatalf("%s read accepted", name)
		}
	}
	dmCtx := requestctx.WithPrincipal(context.Background(), principal)
	if _, err := handler(dmCtx, map[string]interface{}{"session_id": peerID}); err == nil {
		t.Fatal("group read accepted without group context")
	}
}

func TestGroupScrollMergesByTimestamp(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	bob := newPeerFixture(t, "bob")
	peers := map[string]*memory.ProfileStore{"alice": alice, "bob": bob}

	const groupKey = "discord:chan1:userA"
	const peerGroupKey = "discord:chan1:userB"
	anchor := deliverAs(t, bob, "bob", peerGroupKey, "group needle here", "peer answer")
	peerID, err := bob.ActiveSessionID(context.Background(), "bob", peerGroupKey, mustGeneration(t, bob, peerGroupKey))
	if err != nil || peerID == "" {
		t.Fatalf("peer session id: %v", err)
	}

	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "userA", Assurance: identity.AssuranceDiscordGateway}
	ctx := requestctx.WithPrincipal(context.Background(), principal)
	live, err := alice.ResolveSessionContext(context.Background(), "alice", groupKey, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	deliverAs(t, alice, "alice", groupKey, "live opener", "live answer")
	ctx = groupContext(ctx, groupKey, live.Generation, "discord", "chan1")

	scroll, err := NewHandler(alice, peers)(ctx, map[string]interface{}{"session_id": peerID, "around_message_id": float64(anchor), "window": float64(5)})
	if err != nil {
		t.Fatalf("group scroll rejected: %v", err)
	}
	if !strings.Contains(scroll.Content, "group needle here") {
		t.Fatalf("group scroll missing content: %s", scroll.Content)
	}
	envelope := decodeEnvelope(t, scroll.Content)
	if envelope["profile"] != "group" || envelope["anchor_profile"] != "bob" {
		t.Fatalf("group scroll missing attribution: %+v", envelope)
	}
}

func TestBrowseGroupScopeShowsDMsPlusLiveGroup(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	bob := newPeerFixture(t, "bob")
	peers := map[string]*memory.ProfileStore{"alice": alice, "bob": bob}

	const groupKey = "imessage:chat123:userA"
	deliverAs(t, alice, "alice", groupKey, "live opener", "noted")
	deliverAs(t, alice, "alice", "imessage:dm:userA", "dm note", "noted")
	deliverAs(t, alice, "alice", "imessage:chat999:userA", "other group note", "noted")
	deliverAs(t, bob, "bob", "imessage:chat123:userB", "peer note", "acked")
	deliverAs(t, bob, "bob", "imessage:dm:userB", "peer secret dm", "acked")
	deliverAs(t, bob, "bob", "imessage:chat777:userB", "peer other group", "acked")

	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "imessage", ExternalID: "userA", Assurance: identity.AssuranceBlueBubblesWebhook}
	ctx := requestctx.WithPrincipal(context.Background(), principal)
	session, err := alice.ResolveSessionContext(context.Background(), "alice", groupKey, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx = groupContext(ctx, groupKey, session.Generation, "imessage", "chat123")

	result, err := NewHandler(alice, peers)(ctx, map[string]interface{}{})
	if err != nil {
		t.Fatal(err)
	}
	content := result.Content
	for _, want := range []string{"dm note", "other group note", "peer note"} {
		if !strings.Contains(content, want) {
			t.Fatalf("browse omits %q: %s", want, content)
		}
	}
	if strings.Contains(content, "peer secret dm") || strings.Contains(content, "peer other group") {
		t.Fatalf("browse leaks peer-only sessions: %s", content)
	}
}

func TestSingleMemberLiveGroupReadRejected(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	peers := map[string]*memory.ProfileStore{"alice": alice}

	const groupKey = "discord:chan1:userA"
	deliverAs(t, alice, "alice", groupKey, "live opener", "live answer")
	liveID, err := alice.ActiveSessionID(context.Background(), "alice", groupKey, mustGeneration(t, alice, groupKey))
	if err != nil || liveID == "" {
		t.Fatalf("live session id: %v", err)
	}
	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "userA", Assurance: identity.AssuranceDiscordGateway}
	ctx := requestctx.WithPrincipal(context.Background(), principal)
	live, err := alice.ResolveSessionContext(context.Background(), "alice", groupKey, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx = groupContext(ctx, groupKey, live.Generation, "discord", "chan1")

	if _, err := NewHandler(alice, peers)(ctx, map[string]interface{}{"session_id": liveID}); err == nil {
		t.Fatal("live-only group read accepted")
	}
}

func mustActiveID(t *testing.T, store *memory.ProfileStore, owner, key string) string {
	t.Helper()
	id, err := store.ActiveSessionID(context.Background(), owner, key, mustGeneration(t, store, key))
	if err != nil || id == "" {
		t.Fatalf("active session id for %q: %v", key, err)
	}
	return id
}

func mustGeneration(t *testing.T, store *memory.ProfileStore, key string) int {
	t.Helper()
	session, err := store.ResolveSessionContext(context.Background(), store.Profile(), key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return session.Generation
}

func groupScopeSet(t *testing.T, content string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, item := range decodeResults(t, content) {
		profile, _ := item["profile"].(string)
		scope, _ := item["scope"].(string)
		out[profile+"/"+scope] = true
	}
	return out
}

func TestCrossProfileScopesRespectLiveGroupAndOwnerState(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	bob := newPeerFixture(t, "bob")
	peers := map[string]*memory.ProfileStore{"alice": alice, "bob": bob}

	const discordGeneralA = "discord:general:userA"
	const discordGeneralB = "discord:general:userB"
	const discordOtherA = "discord:other:userA"
	const discordOtherB = "discord:other:userB"
	const imessageGroupA = "imessage:chat123:userA"
	const imessageGroupB = "imessage:chat123:userB"
	const imessageOtherA = "imessage:chat999:userA"

	deliverAs(t, alice, "alice", discordGeneralA, "sharedneedle alice general", "noted")
	deliverAs(t, alice, "alice", discordOtherA, "sharedneedle alice other discord", "noted")
	deliverAs(t, alice, "alice", imessageGroupA, "sharedneedle alice imessage group", "noted")
	deliverAs(t, alice, "alice", imessageOtherA, "sharedneedle alice other imessage", "noted")
	deliverAs(t, alice, "alice", "discord:dm:userA", "sharedneedle alice dm", "noted")
	deliverAs(t, bob, "bob", discordGeneralB, "sharedneedle bob general", "acked")
	deliverAs(t, bob, "bob", discordOtherB, "sharedneedle bob other discord", "acked")
	deliverAs(t, bob, "bob", imessageGroupB, "sharedneedle bob imessage group", "acked")
	deliverAs(t, bob, "bob", "discord:dm:userB", "sharedneedle bob dm secret", "acked")

	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "userA", Assurance: identity.AssuranceDiscordGateway}
	baseCtx := requestctx.WithPrincipal(context.Background(), principal)
	handler := NewHandler(alice, peers)

	discordSession, err := alice.ResolveSessionContext(context.Background(), "alice", discordGeneralA, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	discordCtx := groupContext(baseCtx, discordGeneralA, discordSession.Generation, "discord", "general")
	result, err := handler(discordCtx, map[string]interface{}{"query": "sharedneedle", "limit": float64(10)})
	if err != nil {
		t.Fatal(err)
	}
	scopes := groupScopeSet(t, result.Content)
	for _, want := range []string{
		"alice/group:discord:other",
		"alice/group:imessage:chat123",
		"alice/group:imessage:chat999",
		"alice/dm",
		"bob/group:discord:general",
	} {
		if !scopes[want] {
			t.Fatalf("Discord general discovery missing %s: %v\n%s", want, scopes, result.Content)
		}
	}
	for _, leaked := range []string{
		"bob/group:discord:other",
		"bob/group:imessage:chat123",
		"bob/dm",
	} {
		if scopes[leaked] {
			t.Fatalf("Discord general discovery leaked peer scope %s: %v", leaked, scopes)
		}
	}

	// Sender/profile attribution and punctuation are searchable without FTS errors.
	senderResult, err := handler(discordCtx, map[string]interface{}{"query": "bob", "limit": float64(10)})
	if err != nil {
		t.Fatal(err)
	}
	senderScopes := groupScopeSet(t, senderResult.Content)
	if len(senderScopes) != 1 || !senderScopes["bob/group:discord:general"] {
		t.Fatalf("sender/profile search results=%v content=%s", senderScopes, senderResult.Content)
	}
	punctuationResult, err := handler(discordCtx, map[string]interface{}{"query": "bob's message?", "limit": float64(10)})
	if err != nil {
		t.Fatal(err)
	}
	if scopes := groupScopeSet(t, punctuationResult.Content); !scopes["bob/group:discord:general"] {
		t.Fatalf("punctuation query missed peer message: %v content=%s", scopes, punctuationResult.Content)
	}

	imessageSession, err := alice.ResolveSessionContext(context.Background(), "alice", imessageGroupA, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	imessageCtx := groupContext(baseCtx, imessageGroupA, imessageSession.Generation, "imessage", "chat123")
	result, err = handler(imessageCtx, map[string]interface{}{"query": "sharedneedle", "limit": float64(10)})
	if err != nil {
		t.Fatal(err)
	}
	scopes = groupScopeSet(t, result.Content)
	for _, want := range []string{
		"alice/group:discord:general",
		"alice/group:discord:other",
		"alice/group:imessage:chat999",
		"alice/dm",
		"bob/group:imessage:chat123",
	} {
		if !scopes[want] {
			t.Fatalf("iMessage group discovery missing %s: %v\n%s", want, scopes, result.Content)
		}
	}
	for _, leaked := range []string{
		"bob/group:discord:general",
		"bob/group:discord:other",
		"bob/dm",
	} {
		if scopes[leaked] {
			t.Fatalf("iMessage group discovery leaked peer scope %s: %v", leaked, scopes)
		}
	}
}

func TestOwnerNonLiveGroupReadIsOwnerOnlyAndPeerDenied(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	bob := newPeerFixture(t, "bob")
	peers := map[string]*memory.ProfileStore{"alice": alice, "bob": bob}

	const liveKey = "discord:general:userA"
	const livePeerKey = "discord:general:userB"
	const otherOwnerKey = "discord:other:userA"
	const otherPeerKey = "discord:other:userB"
	deliverAs(t, alice, "alice", liveKey, "live alice message", "noted")
	deliverAs(t, bob, "bob", livePeerKey, "live bob peer message", "acked")
	deliverAs(t, alice, "alice", otherOwnerKey, "other alice own message", "noted")
	deliverAs(t, bob, "bob", otherPeerKey, "other bob peer secret", "acked")

	ownerOtherID := mustActiveID(t, alice, "alice", otherOwnerKey)
	peerOtherID := mustActiveID(t, bob, "bob", otherPeerKey)
	aliceLiveID := mustActiveID(t, alice, "alice", liveKey)
	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "userA", Assurance: identity.AssuranceDiscordGateway}
	baseCtx := requestctx.WithPrincipal(context.Background(), principal)
	live, err := alice.ResolveSessionContext(context.Background(), "alice", liveKey, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	liveCtx := groupContext(baseCtx, liveKey, live.Generation, "discord", "general")
	handler := NewHandler(alice, peers)

	ownRead, err := handler(liveCtx, map[string]interface{}{"session_id": ownerOtherID})
	if err != nil {
		t.Fatalf("owner non-live group read rejected: %v", err)
	}
	if !strings.Contains(ownRead.Content, "other alice own message") || strings.Contains(ownRead.Content, "other bob peer secret") {
		t.Fatalf("owner-only read merged peer data or lost own data: %s", ownRead.Content)
	}
	if _, err := handler(liveCtx, map[string]interface{}{"session_id": peerOtherID}); err == nil {
		t.Fatal("peer non-live group read accepted from live group context")
	}
	// Live group read still merges owner + peer slices.
	liveRead, err := handler(liveCtx, map[string]interface{}{"session_id": aliceLiveID})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(liveRead.Content, "live bob peer message") {
		t.Fatalf("live group read omitted peer slice: %s", liveRead.Content)
	}
	// In a DM context the owner can still read their own group history, but no
	// peer group session becomes visible.
	dmRead, err := handler(baseCtx, map[string]interface{}{"session_id": ownerOtherID})
	if err != nil {
		t.Fatalf("owner DM-context read of own group history rejected: %v", err)
	}
	if !strings.Contains(dmRead.Content, "other alice own message") || strings.Contains(dmRead.Content, "other bob peer secret") {
		t.Fatalf("owner DM-context group read wrong: %s", dmRead.Content)
	}
	if _, err := handler(baseCtx, map[string]interface{}{"session_id": peerOtherID}); err == nil {
		t.Fatal("peer group read accepted from DM context")
	}
}

func TestDiscoveryGlobalLimitDoesNotStarveRelevantPeer(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	bob := newPeerFixture(t, "bob")
	peers := map[string]*memory.ProfileStore{"alice": alice, "bob": bob}
	const groupKey = "discord:general:userA"
	const peerKey = "discord:general:userB"
	// Owner has many weak single-term matches; peer has one short strong match.
	for index := 0; index < 5; index++ {
		deliverAs(t, alice, "alice", "discord:dm:userA", "rankneedle "+strings.Repeat("owner filler ", 40), "answer")
	}
	deliverAs(t, bob, "bob", peerKey, "rankneedle rankneedle rankneedle rankneedle rankneedle", "ack")
	deliverAs(t, alice, "alice", groupKey, "live opener", "ok")

	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "userA", Assurance: identity.AssuranceDiscordGateway}
	ctx := requestctx.WithPrincipal(context.Background(), principal)
	live, err := alice.ResolveSessionContext(context.Background(), "alice", groupKey, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx = groupContext(ctx, groupKey, live.Generation, "discord", "general")
	result, err := NewHandler(alice, peers)(ctx, map[string]interface{}{"query": "rankneedle", "limit": float64(1)})
	if err != nil {
		t.Fatal(err)
	}
	results := decodeResults(t, result.Content)
	if len(results) != 1 || results[0]["profile"] != "bob" || results[0]["scope"] != "group:discord:general" {
		t.Fatalf("global limit starved the stronger peer result: %s", result.Content)
	}
}

func TestNewHandlerResolvesPeerMapAtRequestTime(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	bob := newPeerFixture(t, "bob")
	peers := map[string]*memory.ProfileStore{}
	const groupKey = "discord:general:userA"
	const peerKey = "discord:general:userB"
	deliverAs(t, bob, "bob", peerKey, "latepeer needle", "ack")
	handler := NewHandler(alice, peers)
	// Simulate startup completing the shared store map after handler creation.
	peers["alice"] = alice
	peers["bob"] = bob
	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "userA", Assurance: identity.AssuranceDiscordGateway}
	ctx := requestctx.WithPrincipal(context.Background(), principal)
	live, err := alice.ResolveSessionContext(context.Background(), "alice", groupKey, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx = groupContext(ctx, groupKey, live.Generation, "discord", "general")
	result, err := handler(ctx, map[string]interface{}{"query": "latepeer", "limit": float64(10)})
	if err != nil {
		t.Fatal(err)
	}
	scopes := groupScopeSet(t, result.Content)
	if !scopes["bob/group:discord:general"] {
		t.Fatalf("late-bound peer map was not resolved at request time: %v", scopes)
	}
}

func TestCrossProfileReadDoesNotMutateEitherProfileState(t *testing.T) {
	alice := newPeerFixture(t, "alice")
	bob := newPeerFixture(t, "bob")
	peers := map[string]*memory.ProfileStore{"alice": alice, "bob": bob}
	const groupKey = "discord:general:userA"
	const peerKey = "discord:general:userB"
	deliverAs(t, alice, "alice", groupKey, "isolation owner message", "noted")
	deliverAs(t, bob, "bob", peerKey, "isolation peer message", "acked")
	aliceID := mustActiveID(t, alice, "alice", groupKey)
	bobID := mustActiveID(t, bob, "bob", peerKey)
	countMessages := func(store *memory.ProfileStore, owner, sessionID string) int {
		first, last, count, err := store.SessionTranscript(context.Background(), owner, sessionID, 100, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(first)+len(last) != count {
			t.Fatalf("transcript count mismatch: %d != %d", len(first)+len(last), count)
		}
		return count
	}
	beforeAlice := countMessages(alice, "alice", aliceID)
	beforeBob := countMessages(bob, "bob", bobID)
	principal := identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "userA", Assurance: identity.AssuranceDiscordGateway}
	ctx := requestctx.WithPrincipal(context.Background(), principal)
	live, err := alice.ResolveSessionContext(context.Background(), "alice", groupKey, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx = groupContext(ctx, groupKey, live.Generation, "discord", "general")
	handler := NewHandler(alice, peers)
	if _, err := handler(ctx, map[string]interface{}{"query": "isolation"}); err != nil {
		t.Fatal(err)
	}
	if _, err := handler(ctx, map[string]interface{}{"session_id": bobID}); err != nil {
		t.Fatal(err)
	}
	if _, err := handler(ctx, map[string]interface{}{}); err != nil {
		t.Fatal(err)
	}
	afterAlice := countMessages(alice, "alice", aliceID)
	afterBob := countMessages(bob, "bob", bobID)
	if beforeAlice != afterAlice || beforeBob != afterBob {
		t.Fatalf("cross-profile read mutated state: alice %d->%d bob %d->%d", beforeAlice, afterAlice, beforeBob, afterBob)
	}
}
