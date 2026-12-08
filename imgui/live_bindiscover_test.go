package imgui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

type stubImgDiscoverer struct {
	cands []bindiscover.Candidate
	delay time.Duration
}

func (s *stubImgDiscoverer) Discover(ctx context.Context, _ bindiscover.Spec) []bindiscover.Candidate {
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return nil
		}
	}
	return s.cands
}

func waitSDDetectIdle(t *testing.T, u *LiveUI) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		busy := u.detectingSDCLI
		u.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for sd-cli detect")
}

func TestLiveSDCLIAutoDetectZeroOneAndMultipleCandidates(t *testing.T) {
	dataDir := t.TempDir()
	settingsFile := filepath.Join(dataDir, "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"default_quality":"90"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	u, err := NewLiveUI(dataDir)
	if err != nil {
		t.Fatalf("NewLiveUI: %v", err)
	}
	defer func() { _ = u.Close(context.Background()) }()
	if _, err := u.Open(context.Background(), pluginapi.UIOpenParams{
		Settings: map[string]string{pluginapi.SettingPluginDataDir: dataDir},
	}, nil); err != nil {
		t.Fatalf("Open: %v", err)
	}

	// 0 candidates -> error guidance
	sd := &stubImgDiscoverer{}
	u.SetDiscoverer(sd)
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "btn.prompt_detect_sdcli", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitSDDetectIdle(t, u)
	u.mu.Lock()
	if u.detectModalOpen || !strings.Contains(u.errorMsg, "No sd-cli") {
		u.mu.Unlock()
		t.Fatalf("expected zero-match error, got modal=%v err=%q", u.detectModalOpen, u.errorMsg)
	}
	u.mu.Unlock()

	// 1 candidate -> auto-applied & persisted without clobbering default_quality
	sd1 := filepath.Join(t.TempDir(), "sd-cli")
	_ = os.WriteFile(sd1, []byte("bin"), 0o755)
	sd.cands = []bindiscover.Candidate{{Path: sd1, Source: bindiscover.SourceHomebrew, Version: "1.0"}}
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "btn.profiles_detect_sdcli", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitSDDetectIdle(t, u)
	u.mu.Lock()
	if u.customSDCLIPath != filepath.Clean(sd1) {
		u.mu.Unlock()
		t.Fatalf("expected customSDCLIPath=%q, got %q", sd1, u.customSDCLIPath)
	}
	u.mu.Unlock()

	raw, err := os.ReadFile(settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["default_quality"] != "90" || parsed["sd_cli_path"] != filepath.Clean(sd1) {
		t.Fatalf("unexpected settings.json: %v", parsed)
	}

	// >1 candidates -> modal opens, select & apply
	sd2 := filepath.Join(t.TempDir(), "sd")
	_ = os.WriteFile(sd2, []byte("bin2"), 0o755)
	sd.cands = []bindiscover.Candidate{
		{Path: sd1, Source: bindiscover.SourceHomebrew, Version: "1.0"},
		{Path: sd2, Source: bindiscover.SourceSystem, Version: "1.1"},
	}
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "btn.prompt_detect_sdcli", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitSDDetectIdle(t, u)
	u.mu.Lock()
	if !u.detectModalOpen {
		u.mu.Unlock()
		t.Fatalf("expected detect modal open")
	}
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("detect modal tree invalid: %v", err)
	}

	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "img.detect_select", Kind: pluginapi.UIEventSelect, Value: "1"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "img.detect_apply", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	if u.detectModalOpen || u.customSDCLIPath != filepath.Clean(sd2) {
		u.mu.Unlock()
		t.Fatalf("expected customSDCLIPath=%q, got %q", sd2, u.customSDCLIPath)
	}
	u.mu.Unlock()
}
