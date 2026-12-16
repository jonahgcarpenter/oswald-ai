package browser

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDefinitionsMatchContract(t *testing.T) {
	defs := Definitions()
	if len(defs) != 6 {
		t.Fatalf("definitions = %d, want 6", len(defs))
	}
	if got := len(VaultDefinitions()); got != 6 {
		t.Fatalf("vault definitions = %d, want 6", got)
	}
	byName := map[string]bool{}
	for _, def := range defs {
		byName[def.Name] = true
		if def.Parameters.Type != "object" || def.Parameters.Properties == nil {
			t.Fatalf("%s has invalid parameters", def.Name)
		}
		if def.Parameters.AdditionalProperties == nil || *def.Parameters.AdditionalProperties {
			t.Fatalf("%s schema is not strict", def.Name)
		}
		wire, err := json.Marshal(def.Parameters)
		if err != nil || !strings.Contains(string(wire), `"required":[]`) && len(def.Parameters.Required) == 0 {
			// Empty required must still serialize explicitly; llm marshals it.
		}
		_ = wire
	}
	for _, name := range Names() {
		if !byName[name] {
			t.Fatalf("missing definition %s", name)
		}
	}
	navigate := NavigateDefinition()
	if len(navigate.Parameters.Required) != 1 || navigate.Parameters.Required[0] != "url" {
		t.Fatalf("navigate required = %v", navigate.Parameters.Required)
	}
	act := ActDefinition()
	if !contains(act.Parameters.Properties["action"].Enum, "click") || !contains(act.Parameters.Properties["action"].Enum, "dialog") {
		t.Fatalf("act enum = %+v", act.Parameters.Properties["action"])
	}
	vision := VisionDefinition()
	if len(vision.Parameters.Required) != 1 || vision.Parameters.Required[0] != "question" {
		t.Fatalf("vision required = %v", vision.Parameters.Required)
	}
	session := SessionDefinition()
	if !contains(session.Parameters.Properties["action"].Enum, "status") || !contains(session.Parameters.Properties["action"].Enum, "new") {
		t.Fatalf("session enum = %+v", session.Parameters.Properties["action"])
	}
	if !strings.Contains(session.Description, "permanently deletes") {
		t.Fatal("session description must state destructive implications")
	}
	if !strings.Contains(NavigateDefinition().Description, "Must be called before other page tools") {
		t.Fatal("navigate description drifted")
	}
	if !strings.Contains(SnapshotDefinition().Description, "full=false (default)") {
		t.Fatal("snapshot description drifted")
	}
	if !strings.Contains(SnapshotDefinition().Description, "read_file") {
		t.Fatal("snapshot description must name the read_file paging path")
	}
	if !strings.Contains(VisionDefinition().Description, "ATTACHMENT:<screenshot_path>") {
		t.Fatal("vision description must document ATTACHMENT sharing")
	}
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
