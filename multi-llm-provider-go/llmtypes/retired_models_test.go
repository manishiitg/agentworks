package llmtypes

import "testing"

func TestResolveRetiredModelID(t *testing.T) {
	if got, retired := ResolveRetiredModelID("muse-cli", "muse-ember-1.0"); !retired || got != "muse-ember-1.1" {
		t.Fatalf("muse-ember-1.0 -> (%q, %v), want (muse-ember-1.1, true)", got, retired)
	}
	if got, retired := ResolveRetiredModelID("MUSE-CLI", " MUSE-EMBER-1.0 "); !retired || got != "muse-ember-1.1" {
		t.Fatalf("case-insensitive lookup -> (%q, %v), want (muse-ember-1.1, true)", got, retired)
	}
	if got, retired := ResolveRetiredModelID("", "muse-ember-1.0"); !retired || got != "muse-ember-1.1" {
		t.Fatalf("empty provider lookup -> (%q, %v), want (muse-ember-1.1, true)", got, retired)
	}
	if got, retired := ResolveRetiredModelID("codex-cli", "muse-ember-1.0"); retired || got != "muse-ember-1.0" {
		t.Fatalf("wrong provider must not remap -> (%q, %v)", got, retired)
	}
	if got, retired := ResolveRetiredModelID("muse-cli", "muse-ember-1.1"); retired || got != "muse-ember-1.1" {
		t.Fatalf("active model must stay unchanged -> (%q, %v)", got, retired)
	}
	if !IsRetiredModelID("muse-cli", "muse-ember-1.0") || IsRetiredModelID("muse-cli", "muse-ember-1.1") {
		t.Fatal("IsRetiredModelID mismatch")
	}
	if got := CurrentModelID("muse-cli", "muse-ember-1.0"); got != "muse-ember-1.1" {
		t.Fatalf("CurrentModelID = %q, want muse-ember-1.1", got)
	}
	if got := CurrentModelID("pi-cli", "deepseek/deepseek-v4-flash"); got != "deepseek/deepseek-flash" {
		t.Fatalf("Pi retired DeepSeek Flash = %q, want deepseek/deepseek-flash", got)
	}
	if got := CurrentModelID("pi-cli", "openrouter/deepseek/deepseek-v4-flash-20260423"); got != "openrouter/deepseek/deepseek-v4-flash-20260423" {
		t.Fatalf("an OpenRouter DeepSeek id must stay = %q", got)
	}
}
