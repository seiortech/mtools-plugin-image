package imgproc

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAIProfileStoreRoundtripAndRedaction(t *testing.T) {
	dir := t.TempDir()
	store := NewAIProfileStore(dir)

	list := store.List()
	if len(list) != 5 {
		t.Fatalf("expected 5 recommended profiles (2 OpenAI, 1 Gemini, 2 Local), got %d", len(list))
	}
	for _, pr := range list {
		if pr.Mode == "api" && pr.Provider != AIProviderOpenAI && pr.Provider != AIProviderGemini {
			t.Fatalf("built-in API presets must only be OpenAI or Gemini, got %s (%s)", pr.ID, pr.Provider)
		}
	}

	// Set preset override with secret API key and mark local acknowledged
	if err := store.SetPresetOverride("preset:openai:gpt-image-1", AIProfileOverride{
		APIKey: "sk-super-secret-value-12345",
	}); err != nil {
		t.Fatalf("SetPresetOverride: %v", err)
	}
	if err := store.MarkLocalAcknowledged("preset:local:sd15-inpaint"); err != nil {
		t.Fatalf("MarkLocalAcknowledged: %v", err)
	}

	// Add custom API profile (loopback opt-in)
	customAPI := AIModelProfile{
		ID:             "custom-local-api",
		Name:           "Local Comfy Bridge",
		Mode:           "api",
		Provider:       AIProviderOpenAICompat,
		BaseURL:        "http://127.0.0.1:8188/v1",
		AllowLocalHTTP: true,
		Model:          "flux-dev",
		SupportsMask:   true,
	}
	if err := store.UpsertCustom(customAPI); err != nil {
		t.Fatalf("UpsertCustom(api): %v", err)
	}

	// Reject non-loopback HTTP custom profile
	badHTTP := customAPI
	badHTTP.ID = "bad-http"
	badHTTP.BaseURL = "http://api.example.com/v1"
	if err := store.UpsertCustom(badHTTP); !errors.Is(err, ErrInvalidEndpointURL) {
		t.Fatalf("expected ErrInvalidEndpointURL for non-loopback HTTP, got %v", err)
	}

	// Reject bad extension for custom local model
	badLocal := AIModelProfile{
		ID:        "bad-local",
		Name:      "Bad Local",
		Mode:      "local",
		Provider:  AIProviderLocalSDCPP,
		ModelPath: filepath.Join(dir, "weights.bin"),
	}
	if err := store.UpsertCustom(badLocal); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("expected ErrUnsupportedFormat for .bin local model, got %v", err)
	}

	// Verify String() redacts APIKey
	gotPreset, ok := store.Get("preset:openai:gpt-image-1")
	if !ok {
		t.Fatalf("missing preset after override")
	}
	if strings.Contains(gotPreset.String(), "sk-super-secret-value-12345") {
		t.Fatalf("AIModelProfile.String leaked API key: %s", gotPreset.String())
	}

	// Reload from disk and verify persistence + 0600 permissions on Unix
	reloaded := NewAIProfileStore(dir)
	p2, ok := reloaded.Get("preset:openai:gpt-image-1")
	if !ok || p2.APIKey != "sk-super-secret-value-12345" {
		t.Fatalf("expected persisted API key after reload, got %+v", p2)
	}
	if !reloaded.IsLocalAcknowledged("preset:local:sd15-inpaint") {
		t.Fatalf("expected local acknowledgment persisted")
	}
	if _, ok := reloaded.Get("custom-local-api"); !ok {
		t.Fatalf("expected custom profile persisted")
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(dir, aiProfilesFileName))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 permissions on ai_profiles.json, got %o", st.Mode().Perm())
		}
	}

	if err := reloaded.DeleteCustom("custom-local-api"); err != nil {
		t.Fatalf("DeleteCustom: %v", err)
	}
	if _, ok := reloaded.Get("custom-local-api"); ok {
		t.Fatalf("expected custom profile deleted")
	}
}

func TestAIProfileSharedProviderKeysAndLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	store := NewAIProfileStore(dir)

	// Setting OpenAI key once must populate both GPT Image presets
	if err := store.SetProviderKey(AIProviderOpenAI, "sk-shared-openai"); err != nil {
		t.Fatalf("SetProviderKey(openai): %v", err)
	}
	reloaded := NewAIProfileStore(dir)
	for _, id := range []string{"preset:openai:gpt-image-1", "preset:openai:gpt-image-1-mini"} {
		p, ok := reloaded.Get(id)
		if !ok || p.APIKey != "sk-shared-openai" {
			t.Fatalf("expected shared OpenAI key on %s, got ok=%v key=%q", id, ok, p.APIKey)
		}
	}
	if err := reloaded.SetProviderKey(AIProviderOpenAI, ""); err != nil {
		t.Fatalf("clear SetProviderKey: %v", err)
	}
	if p, _ := reloaded.Get("preset:openai:gpt-image-1"); p.APIKey != "" {
		t.Fatalf("expected cleared OpenAI key, got %q", p.APIKey)
	}

	// Legacy ai_profiles.json with Cloudflare preset_override migrates cleanly into CustomProfiles
	legacyJSON := `{
  "schema": 1,
  "default_profile_id": "preset:cloudflare:flux-2-klein-4b",
  "preset_overrides": {
    "preset:openai:gpt-image-1": { "api_key": "sk-legacy-oa" },
    "preset:cloudflare:flux-2-klein-4b": {
      "api_key": "cf-legacy-tok",
      "base_url": "https://api.cloudflare.com/client/v4/accounts/acct999/ai/run"
    }
  }
}`
	legacyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacyDir, aiProfilesFileName), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	migrated := NewAIProfileStore(legacyDir)
	if got := migrated.ProviderKey(AIProviderOpenAI); got != "sk-legacy-oa" {
		t.Fatalf("expected migrated OpenAI key, got %q", got)
	}
	if def := migrated.DefaultProfileID(); def != "migrated-cloudflare-flux-2-klein-4b" {
		t.Fatalf("expected migrated default profile ID, got %q", def)
	}
	cf, ok := migrated.Get("migrated-cloudflare-flux-2-klein-4b")
	if !ok || cf.BuiltIn || cf.Provider != AIProviderCloudflare || cf.APIKey != "cf-legacy-tok" {
		t.Fatalf("expected migrated custom Cloudflare profile, got ok=%v %+v", ok, cf)
	}

	if !LooksLikeCloudflareWorkersAIURL("https://api.cloudflare.com/client/v4/accounts/abc/ai/run/@cf/black-forest-labs/flux-1-schnell") {
		t.Fatal("expected LooksLikeCloudflareWorkersAIURL true for Cloudflare URL")
	}
	if LooksLikeCloudflareWorkersAIURL("https://api.openai.com/v1") {
		t.Fatal("expected LooksLikeCloudflareWorkersAIURL false for OpenAI URL")
	}
}
