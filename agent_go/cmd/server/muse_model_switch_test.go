package server

import (
	"context"
	"testing"
)

// A model or effort change alone is reported as model-only, so a Muse serve chat
// switches its model in place; a tool or provider change still restarts the CLI.
func TestRuntimeChangeReportsModelOnly(t *testing.T) {
	store, _ := memoryProductConversationStore()
	profile := singletonConversationProfile()
	ctx := context.Background()
	binding, err := resolveProductConversationBinding(ctx, "user-1", profile, "")
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.resolveOrCreate(ctx, "user-1", profile, binding, "session-x")
	if err != nil {
		t.Fatal(err)
	}
	bind := func(provider, model, effort string, servers []string) (bool, bool) {
		t.Helper()
		_, restart, modelOnly, err := store.bindRuntimeConfigurationChange(ctx, "user-1", profile, record.ConversationKey, provider, model, effort, servers, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return restart, modelOnly
	}
	if restart, _ := bind("muse-cli", "model-a", "medium", nil); restart {
		t.Fatal("first bind restarted")
	}
	if restart, modelOnly := bind("muse-cli", "model-b", "medium", nil); !restart || !modelOnly {
		t.Fatalf("model change: restart=%v modelOnly=%v", restart, modelOnly)
	}
	if restart, modelOnly := bind("muse-cli", "model-b", "high", nil); !restart || !modelOnly {
		t.Fatalf("effort change: restart=%v modelOnly=%v", restart, modelOnly)
	}
	if restart, modelOnly := bind("muse-cli", "model-c", "high", []string{"tool-server"}); !restart || modelOnly {
		t.Fatalf("model and tools change: restart=%v modelOnly=%v", restart, modelOnly)
	}
	if restart, modelOnly := bind("codex-cli", "model-c", "high", []string{"tool-server"}); !restart || modelOnly {
		t.Fatalf("provider change: restart=%v modelOnly=%v", restart, modelOnly)
	}
}
