package discord

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	gatewayruntime "github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/runtime"
)

func TestDiscordSlashCommandRegistration(t *testing.T) {
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)
	dg.registerSlashCommands()
	commands := ts.registeredCommands()
	if len(commands) != 8 {
		t.Fatalf("registered commands=%d, want 8: %+v", len(commands), commands)
	}
	names := make(map[string]map[string]any, len(commands))
	for _, command := range commands {
		name, _ := command["name"].(string)
		names[name] = command
	}
	for _, want := range []string{"help", "new", "stop", "approve", "deny", "compact", "queue", "model"} {
		if names[want] == nil {
			t.Fatalf("missing slash command %q: %+v", want, commands)
		}
	}
	queueOptions, _ := names["queue"]["options"].([]any)
	if len(queueOptions) != 1 || queueOptions[0].(map[string]any)["required"] != true {
		t.Fatalf("queue prompt option wrong: %+v", names["queue"])
	}
}

func TestDiscordSlashCommandRawMapping(t *testing.T) {
	stringOption := func(name, value string) discordInteractionOption {
		raw, _ := json.Marshal(value)
		return discordInteractionOption{Name: name, Type: discordOptionTypeString, Value: raw}
	}
	boolOption := func(name string, value bool) discordInteractionOption {
		raw, _ := json.Marshal(value)
		return discordInteractionOption{Name: name, Type: discordOptionTypeBoolean, Value: raw}
	}
	tests := []struct {
		name    string
		command string
		options []discordInteractionOption
		want    string
		ok      bool
	}{
		{name: "help", command: "help", want: "/help", ok: true},
		{name: "help target", command: "help", options: []discordInteractionOption{stringOption("command", "new")}, want: "/help new", ok: true},
		{name: "new", command: "new", want: "/new", ok: true},
		{name: "stop", command: "stop", want: "/stop", ok: true},
		{name: "approve", command: "approve", want: "/approve", ok: true},
		{name: "deny", command: "deny", want: "/deny", ok: true},
		{name: "compact", command: "compact", want: "/compact", ok: true},
		{name: "queue", command: "queue", options: []discordInteractionOption{stringOption("prompt", "synthetic prompt")}, want: "/queue synthetic prompt", ok: true},
		{name: "queue missing prompt", command: "queue", ok: false},
		{name: "model", command: "model", want: "/model", ok: true},
		{name: "model selection", command: "model", options: []discordInteractionOption{stringOption("selection", "example/model")}, want: "/model example/model", ok: true},
		{name: "model fav", command: "model", options: []discordInteractionOption{stringOption("selection", "fav add example/model")}, want: "/model fav add example/model", ok: true},
		{name: "model global", command: "model", options: []discordInteractionOption{stringOption("selection", "example/model"), boolOption("global", true)}, want: "/model example/model --global", ok: true},
		{name: "unknown", command: "unknown", ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := discordSlashCommandRaw(tc.command, tc.options)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("raw=%q ok=%t, want %q ok=%t", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestDiscordSlashCommandDispatchesThroughRuntime(t *testing.T) {
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)
	rawCommands := make(chan string, 2)
	service, err := commands.NewServiceWithCommands(
		commands.Command{Handler: commands.HandlerFunc{
			DefinitionValue: commands.Definition{Name: "help", Summary: "Help."},
			ExecuteFunc: func(_ context.Context, req commands.Request) (commands.Result, error) {
				rawCommands <- req.Raw
				return commands.Result{Text: "Commands: /help"}, nil
			},
		}},
		commands.Command{Handler: commands.HandlerFunc{
			DefinitionValue: commands.Definition{Name: "queue", Summary: "Queue."},
			ExecuteFunc: func(_ context.Context, req commands.Request) (commands.Result, error) {
				rawCommands <- req.Raw
				return commands.Result{Text: "queued"}, nil
			},
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	dg.Runtime = gatewayruntime.Dependencies{Commands: service, Log: config.NewLogger(config.LevelError)}

	slashInteraction := func(name string, options []discordInteractionOption) InteractionCreate {
		var interaction InteractionCreate
		interaction.ID = "slash-1"
		interaction.ApplicationID = "9001"
		interaction.Token = "interaction-token"
		interaction.Type = interactionTypeApplicationCommand
		interaction.ChannelID = "channel-1"
		interaction.Data.Name = name
		interaction.Data.Options = options
		interaction.Member = &discordInteractionMember{User: discordInteractionUser{ID: "123", Username: "Alice"}}
		return interaction
	}

	dg.handleReceivedInteraction(slashInteraction("help", nil), "req-help", time.Now())
	select {
	case raw := <-rawCommands:
		if raw != "/help" {
			t.Fatalf("help raw=%q, want /help", raw)
		}
	case <-time.After(time.Second):
		t.Fatal("help command was not dispatched")
	}
	deadline := time.Now().Add(time.Second)
	for len(ts.followupPayloads()) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if callbacks := ts.callbackPayloads(); len(callbacks) != 1 || callbacks[0]["type"] != float64(interactionResponseDeferredChannelMessage) {
		t.Fatalf("slash defer callback=%+v", callbacks)
	}
	data, _ := ts.callbackPayloads()[0]["data"].(map[string]any)
	if data["flags"] != float64(interactionMessageFlagEphemeral) {
		t.Fatalf("slash defer was not ephemeral: %+v", data)
	}
	if followups := ts.followupPayloads(); len(followups) != 1 || followups[0]["content"] != "Commands: /help" {
		t.Fatalf("slash followup=%+v", followups)
	}

	promptRaw, _ := json.Marshal("synthetic prompt")
	dg.handleReceivedInteraction(slashInteraction("queue", []discordInteractionOption{{Name: "prompt", Type: discordOptionTypeString, Value: promptRaw}}), "req-queue", time.Now())
	select {
	case raw := <-rawCommands:
		if raw != "/queue synthetic prompt" {
			t.Fatalf("queue raw=%q", raw)
		}
	case <-time.After(time.Second):
		t.Fatal("queue command was not dispatched")
	}
	deadline = time.Now().Add(time.Second)
	for len(ts.followupPayloads()) < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if followups := ts.followupPayloads(); len(followups) != 2 || followups[1]["content"] != "queued" {
		t.Fatalf("queue followup=%+v", followups)
	}
}

func TestDiscordSlashCommandRejectsMissingRequiredOption(t *testing.T) {
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)
	var interaction InteractionCreate
	interaction.ID = "slash-bad"
	interaction.Token = "interaction-token"
	interaction.Type = interactionTypeApplicationCommand
	interaction.ChannelID = "channel-1"
	interaction.Data.Name = "queue"
	interaction.Member = &discordInteractionMember{User: discordInteractionUser{ID: "123"}}
	dg.handleReceivedInteraction(interaction, "req-bad", time.Now())
	callbacks := ts.callbackPayloads()
	if len(callbacks) != 1 || callbacks[0]["type"] != float64(interactionResponseChannelMessageWithSource) {
		t.Fatalf("missing option callback=%+v", callbacks)
	}
	data, _ := callbacks[0]["data"].(map[string]any)
	if data["flags"] != float64(interactionMessageFlagEphemeral) || !strings.Contains(data["content"].(string), "Unsupported") {
		t.Fatalf("missing option rejection=%+v", data)
	}
}
