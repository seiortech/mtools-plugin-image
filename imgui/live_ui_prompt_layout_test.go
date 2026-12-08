package imgui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestLiveUIAIPromptFlowAndProfilesModal(t *testing.T) {
	dir := t.TempDir()
	imgPath := writeTinyPNG(t, dir, "sample.png")

	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = live.Close(context.Background()) })

	_, err = live.OpenWithFiles(context.Background(), pluginapi.UIOpenParams{
		Tool: "image",
		Lang: "en",
		Settings: map[string]string{
			pluginapi.SettingPluginDataDir: dir,
		},
	}, []string{imgPath}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Switch to Edit & Erase -> AI Prompt
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 1, Node: "tab.mode", Kind: pluginapi.UIEventChange, Value: "edit"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 2, Node: "edit.tool.ai_prompt", Kind: pluginapi.UIEventClick}, nil)

	live.mu.Lock()
	tree := live.buildTreeLocked()
	live.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("ai_prompt tree.Validate failed: %v", err)
	}

	// Open Profiles modal -> create custom local-HTTP API profile -> Save
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 3, Node: "btn.prompt_profiles", Kind: pluginapi.UIEventClick}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 4, Node: "btn.profiles_new_api", Kind: pluginapi.UIEventClick}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 5, Node: "profiles.name", Kind: pluginapi.UIEventChange, Value: "My Custom Endpoint"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 6, Node: "profiles.base_url", Kind: pluginapi.UIEventChange, Value: "http://127.0.0.1:8188/v1"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 7, Node: "profiles.model", Kind: pluginapi.UIEventChange, Value: "flux-dev"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 8, Node: "chk.profiles_allow_local_http", Kind: pluginapi.UIEventClick}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 9, Node: "btn.profiles_save", Kind: pluginapi.UIEventClick}, nil)

	live.mu.Lock()
	if live.profilesModalOpen || live.profileFormErr != "" {
		t.Fatalf("expected modal closed with no form error, open=%v err=%q", live.profilesModalOpen, live.profileFormErr)
	}
	savedID := live.promptProfileID
	tree = live.buildTreeLocked()
	live.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("tree.Validate after profile save: %v", err)
	}

	// Verify persistence across new AIProfileStore
	reloaded := imgproc.NewAIProfileStore(dir)
	if p, ok := reloaded.Get(savedID); !ok || p.Name != "My Custom Endpoint" {
		t.Fatalf("expected persisted custom profile %q, got ok=%v p=%+v", savedID, ok, p)
	}

	// Verify tracked promptResultFiles are removed on Close()
	tempRes := filepath.Join(dir, "prompt_temp.png")
	if err := os.WriteFile(tempRes, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	live.promptResultFiles[tempRes] = struct{}{}
	live.mu.Unlock()

	if err := live.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(tempRes); !os.IsNotExist(err) {
		t.Fatalf("expected tracked promptResultFile %s removed on Close", tempRes)
	}
}

func TestLiveUILocalWarningModalAndDiskGuard(t *testing.T) {
	dir := t.TempDir()
	imgPath := writeTinyPNG(t, dir, "sample.png")

	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = live.Close(context.Background()) })

	_, err = live.OpenWithFiles(context.Background(), pluginapi.UIOpenParams{
		Tool: "image",
		Lang: "en",
		Settings: map[string]string{
			pluginapi.SettingPluginDataDir: dir,
		},
	}, []string{imgPath}, nil)
	if err != nil {
		t.Fatal(err)
	}

	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 1, Node: "tab.mode", Kind: pluginapi.UIEventChange, Value: "edit"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 2, Node: "edit.tool.ai_prompt", Kind: pluginapi.UIEventClick}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 3, Node: "edit.prompt_profile", Kind: pluginapi.UIEventChange, Value: "preset:local:sd15-inpaint"}, nil)

	// Clicking Download Engine & Model without prior acknowledgment must open the blocking local warning dialog
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 4, Node: "btn.prompt_dl_local", Kind: pluginapi.UIEventClick}, nil)

	live.mu.Lock()
	if !live.localWarnOpen || live.localWarnPendingAction != "download" {
		live.mu.Unlock()
		t.Fatalf("expected localWarnOpen=true action=download, got open=%v action=%q", live.localWarnOpen, live.localWarnPendingAction)
	}
	tree := live.buildTreeLocked()
	live.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("local warning dialog tree.Validate failed: %v", err)
	}

	// "Use API Model Instead" switches back to default API profile and closes modal
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 5, Node: "btn.prompt_local_warn_use_api", Kind: pluginapi.UIEventClick}, nil)
	live.mu.Lock()
	if live.localWarnOpen || live.promptProfileID != imgproc.DefaultAPIProfileID {
		live.mu.Unlock()
		t.Fatalf("expected switch to API profile %q, got open=%v id=%q", imgproc.DefaultAPIProfileID, live.localWarnOpen, live.promptProfileID)
	}
	live.mu.Unlock()

	// Switch back to local, trigger apply, and confirm acknowledgment persists
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 6, Node: "edit.prompt_profile", Kind: pluginapi.UIEventChange, Value: "preset:local:sd15-inpaint"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 7, Node: "edit.prompt_text", Kind: pluginapi.UIEventChange, Value: "warm sunset"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 8, Node: "btn.prompt_apply", Kind: pluginapi.UIEventClick}, nil)

	live.mu.Lock()
	if !live.localWarnOpen || live.localWarnPendingAction != "apply" {
		live.mu.Unlock()
		t.Fatalf("expected localWarnOpen=true action=apply, got open=%v action=%q", live.localWarnOpen, live.localWarnPendingAction)
	}
	live.mu.Unlock()

	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 9, Node: "btn.prompt_local_warn_confirm", Kind: pluginapi.UIEventClick}, nil)
	live.mu.Lock()
	ack := live.aiProfileStore.IsLocalAcknowledged("preset:local:sd15-inpaint")
	live.mu.Unlock()
	if !ack {
		t.Fatalf("expected local profile marked acknowledged after confirm")
	}
}

func TestLiveUIRedesignedProfilesModalAndCustomCloudflare(t *testing.T) {
	dir := t.TempDir()
	imgPath := writeTinyPNG(t, dir, "sample.png")

	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = live.Close(context.Background()) })

	_, err = live.OpenWithFiles(context.Background(), pluginapi.UIOpenParams{
		Tool: "image",
		Lang: "en",
		Settings: map[string]string{
			pluginapi.SettingPluginDataDir: dir,
		},
	}, []string{imgPath}, nil)
	if err != nil {
		t.Fatal(err)
	}

	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 1, Node: "tab.mode", Kind: pluginapi.UIEventChange, Value: "edit"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 2, Node: "edit.tool.ai_prompt", Kind: pluginapi.UIEventClick}, nil)

	// 1. Inline Quick API Key in sidebar unlocks both GPT Image presets
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 3, Node: "prompt.quick_key", Kind: pluginapi.UIEventChange, Value: "sk-inline-openai"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 4, Node: "btn.prompt_quick_key_save", Kind: pluginapi.UIEventClick}, nil)

	live.mu.Lock()
	pMini, ok := live.aiProfileStore.Get("preset:openai:gpt-image-1-mini")
	tree := live.buildTreeLocked()
	live.mu.Unlock()
	if !ok || pMini.APIKey != "sk-inline-openai" {
		t.Fatalf("expected shared OpenAI key on gpt-image-1-mini, got ok=%v key=%q", ok, pMini.APIKey)
	}
	if findLiveNodeByID(tree.Root, "prompt.quick_key_card") != nil {
		t.Fatal("expected inline quick_key_card hidden once OpenAI key is saved")
	}

	// 2. Open modal -> verify non-blocking DialogBase + proper Close label
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 5, Node: "btn.prompt_profiles", Kind: pluginapi.UIEventClick}, nil)
	live.mu.Lock()
	tree = live.buildTreeLocked()
	live.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("presets modal tree.Validate failed: %v", err)
	}
	dlgNode := findLiveNodeByID(tree.Root, "prompt.profiles_dialog")
	if dlgNode == nil {
		t.Fatal("expected prompt.profiles_dialog")
	}
	dlgProps, err := pluginapi.DecodeProps[pluginapi.UIDialogProps](*dlgNode)
	if err != nil {
		t.Fatal(err)
	}
	if dlgProps.Blocking {
		t.Fatal("expected prompt.profiles_dialog Blocking=false for native Escape/X close")
	}
	closeNode := findLiveNodeByID(tree.Root, "btn.profiles_close")
	if closeNode == nil {
		t.Fatal("expected btn.profiles_close")
	}
	closeProps, err := pluginapi.DecodeProps[pluginapi.UIButtonProps](*closeNode)
	if err != nil {
		t.Fatal(err)
	}
	if closeProps.Label != "Close" {
		t.Fatalf("expected btn.profiles_close label \"Close\", got %q", closeProps.Label)
	}

	// 3. Switch to Custom API tab -> blank fields -> paste Cloudflare URL -> 1-click switch -> Save
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 6, Node: "profiles.tabs", Kind: pluginapi.UIEventChange, Value: "custom"}, nil)
	live.mu.Lock()
	if live.profileDraft.BaseURL != "" || live.profileDraft.Model != "" || live.profileDraft.Name != "" {
		live.mu.Unlock()
		t.Fatalf("expected blank custom draft, got %+v", live.profileDraft)
	}
	live.mu.Unlock()

	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 7, Node: "profiles.base_url", Kind: pluginapi.UIEventChange, Value: "https://api.cloudflare.com/client/v4/accounts/acct123/ai/run/@cf/black-forest-labs/flux-1-schnell"}, nil)
	live.mu.Lock()
	tree = live.buildTreeLocked()
	live.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("custom tab tree.Validate failed: %v", err)
	}
	if findLiveNodeByID(tree.Root, "btn.profiles_switch_cf") == nil {
		t.Fatal("expected Cloudflare format hint button when pasting Cloudflare URL under OpenAI-Compatible")
	}

	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 8, Node: "btn.profiles_switch_cf", Kind: pluginapi.UIEventClick}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 9, Node: "profiles.name", Kind: pluginapi.UIEventChange, Value: "My Cloudflare Flux"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 10, Node: "profiles.api_key", Kind: pluginapi.UIEventChange, Value: "cf-tok"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 11, Node: "btn.profiles_save", Kind: pluginapi.UIEventClick}, nil)

	live.mu.Lock()
	if live.profilesModalOpen || live.profileFormErr != "" {
		live.mu.Unlock()
		t.Fatalf("expected modal closed after saving custom Cloudflare profile, open=%v err=%q", live.profilesModalOpen, live.profileFormErr)
	}
	saved, ok := live.aiProfileStore.Get(live.promptProfileID)
	live.mu.Unlock()
	if !ok || saved.Provider != imgproc.AIProviderCloudflare || saved.Name != "My Cloudflare Flux" {
		t.Fatalf("expected active saved Cloudflare profile, got ok=%v %+v", ok, saved)
	}
}

func TestLiveUIFullscreenNonBlockingAndSidebarDisclosures(t *testing.T) {
	dir := t.TempDir()
	imgPath := writeTinyPNG(t, dir, "sample.png")

	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = live.Close(context.Background()) })

	_, err = live.OpenWithFiles(context.Background(), pluginapi.UIOpenParams{
		Tool: "image",
		Lang: "en",
		Settings: map[string]string{
			pluginapi.SettingPluginDataDir: dir,
		},
	}, []string{imgPath}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Open fullscreen -> verify Blocking=false, Escape shortcut in fullscreen.controls, and UIEventClose closes it.
	if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: 1, Node: "btn.fullscreen_both", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	tree := live.buildTreeLocked()
	live.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("fullscreen tree.Validate failed: %v", err)
	}
	fsDlg := findLiveNodeByID(tree.Root, "fullscreen.dialog")
	if fsDlg == nil {
		t.Fatal("expected fullscreen.dialog")
	}
	fsProps, err := pluginapi.DecodeProps[pluginapi.UIDialogProps](*fsDlg)
	if err != nil {
		t.Fatal(err)
	}
	if fsProps.Blocking {
		t.Fatal("expected fullscreen.dialog Blocking=false so Close, Escape, and click outside work")
	}
	if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: 2, Node: "fullscreen.controls", Kind: pluginapi.UIEventShortcut, Value: "Escape"}, nil); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	if live.fullscreenOpen {
		live.mu.Unlock()
		t.Fatal("expected Escape on fullscreen.controls to close fullscreen")
	}
	live.mu.Unlock()

	if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: 3, Node: "btn.fullscreen_both", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: 4, Node: "fullscreen.dialog", Kind: pluginapi.UIEventClose}, nil); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	if live.fullscreenOpen {
		live.mu.Unlock()
		t.Fatal("expected UIEventClose on fullscreen.dialog to close fullscreen")
	}
	live.mu.Unlock()

	// 2. Collapsible queue and per-tab Advanced toggles validate cleanly in both states.
	for i, toggleID := range []string{
		"btn.queue_toggle",
		"btn.compress_adv_toggle",
		"btn.strip_adv_toggle",
		"btn.bg_adv_toggle",
		"btn.local_reqs_toggle",
	} {
		if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: uint64(5 + i), Node: toggleID, Kind: pluginapi.UIEventClick}, nil); err != nil {
			t.Fatalf("toggle %s: %v", toggleID, err)
		}
	}
	for _, tab := range []string{"compress", "resize_crop", "strip_exif", "remove_bg", "edit"} {
		if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: 12, Node: "tab.mode", Kind: pluginapi.UIEventChange, Value: tab}, nil); err != nil {
			t.Fatalf("tab %s: %v", tab, err)
		}
		live.mu.Lock()
		tTree := live.buildTreeLocked()
		live.mu.Unlock()
		if err := tTree.Validate(); err != nil {
			t.Fatalf("tab %s tree.Validate failed: %v", tab, err)
		}
	}

	// 3. Local warning dialog is non-blocking (Blocking=false).
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 13, Node: "edit.tool.ai_prompt", Kind: pluginapi.UIEventClick}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 14, Node: "edit.prompt_profile", Kind: pluginapi.UIEventChange, Value: "preset:local:sd15-inpaint"}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 15, Node: "btn.prompt_dl_local", Kind: pluginapi.UIEventClick}, nil)
	live.mu.Lock()
	warnTree := live.buildTreeLocked()
	live.mu.Unlock()
	if err := warnTree.Validate(); err != nil {
		t.Fatalf("local warn tree.Validate failed: %v", err)
	}
	warnDlg := findLiveNodeByID(warnTree.Root, "prompt.local_warn_dialog")
	if warnDlg == nil {
		t.Fatal("expected prompt.local_warn_dialog")
	}
	warnProps, err := pluginapi.DecodeProps[pluginapi.UIDialogProps](*warnDlg)
	if err != nil {
		t.Fatal(err)
	}
	if warnProps.Blocking {
		t.Fatal("expected prompt.local_warn_dialog Blocking=false")
	}
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 16, Node: "prompt.local_warn_dialog", Kind: pluginapi.UIEventClose}, nil)

	// 4. Custom API list vs form separation when a custom profile exists.
	store := live.ensureAIProfileStoreLocked()
	if err := store.UpsertCustom(imgproc.AIModelProfile{
		ID:       "custom:test-1",
		Name:     "Existing Custom",
		Mode:     "api",
		Provider: imgproc.AIProviderOpenAICompat,
		BaseURL:  "https://example.com/v1",
		Model:    "test-model",
		APIKey:   "sk-test",
	}); err != nil {
		t.Fatal(err)
	}
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 17, Node: "btn.prompt_profiles", Kind: pluginapi.UIEventClick}, nil)
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 18, Node: "profiles.tabs", Kind: pluginapi.UIEventChange, Value: "custom"}, nil)
	live.mu.Lock()
	listTree := live.buildTreeLocked()
	live.mu.Unlock()
	if findLiveNodeByID(listTree.Root, "profiles.custom_list") == nil || findLiveNodeByID(listTree.Root, "profiles.custom_form") != nil {
		t.Fatal("expected Custom API tab to show list only when custom profiles exist")
	}
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 19, Node: "btn.profiles_new_api", Kind: pluginapi.UIEventClick}, nil)
	live.mu.Lock()
	formTree := live.buildTreeLocked()
	live.mu.Unlock()
	if findLiveNodeByID(formTree.Root, "profiles.custom_form") == nil || findLiveNodeByID(formTree.Root, "btn.profiles_custom_back") == nil {
		t.Fatal("expected Custom API form with Back button after clicking + New Custom API")
	}
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 20, Node: "btn.profiles_custom_back", Kind: pluginapi.UIEventClick}, nil)
	live.mu.Lock()
	backTree := live.buildTreeLocked()
	live.mu.Unlock()
	if findLiveNodeByID(backTree.Root, "profiles.custom_list") == nil {
		t.Fatal("expected Back button to return to Custom API list")
	}
}

func TestLiveUIRevealSafeShellPathBothLayouts(t *testing.T) {
	dir := t.TempDir()
	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatalf("NewLiveUI: %v", err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	uncleanAbs := filepath.Join(dir, "nested") + string(filepath.Separator) + ".." + string(filepath.Separator) + "out.png"
	cleanAbs := filepath.Clean(uncleanAbs)
	tooLongAbs := filepath.Join(dir, strings.Repeat("x", 1100)+".png")
	ctrlAbs := filepath.Join(dir, "bad\nout.png")

	for _, collapsed := range []bool{false, true} {
		for _, bad := range []string{"relative/out.png", tooLongAbs, ctrlAbs} {
			live.mu.Lock()
			live.railCollapsed = collapsed
			live.running = false
			live.lastOutPath = bad
			tree := live.buildTreeLocked()
			live.mu.Unlock()
			if err := tree.Validate(); err != nil {
				t.Fatalf("Validate failed (collapsed=%v, path=%q): %v", collapsed, bad, err)
			}
			if findLiveNodeByID(tree.Root, "btn.reveal") != nil {
				t.Fatalf("btn.reveal should not render for invalid path %q (collapsed=%v)", bad, collapsed)
			}
		}

		live.mu.Lock()
		live.railCollapsed = collapsed
		live.running = false
		live.lastOutPath = uncleanAbs
		tree := live.buildTreeLocked()
		live.mu.Unlock()
		if err := tree.Validate(); err != nil {
			t.Fatalf("Validate failed for unclean abs path (collapsed=%v): %v", collapsed, err)
		}
		btn := findLiveNodeByID(tree.Root, "btn.reveal")
		if btn == nil {
			t.Fatalf("expected btn.reveal for cleanable abs path (collapsed=%v)", collapsed)
		}
		props, err := pluginapi.DecodeProps[pluginapi.UIButtonProps](*btn)
		if err != nil {
			t.Fatalf("DecodeProps(btn.reveal): %v", err)
		}
		if props.ShellAction != pluginapi.ShellActionReveal || props.ShellPath != cleanAbs {
			t.Fatalf("collapsed=%v got ShellAction=%q ShellPath=%q, want %q %q", collapsed, props.ShellAction, props.ShellPath, pluginapi.ShellActionReveal, cleanAbs)
		}
	}
}
