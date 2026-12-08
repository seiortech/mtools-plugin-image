package imgui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestLiveHistoryToggleDeleteClearAndCrossProcessSync(t *testing.T) {
	dataDir := t.TempDir()
	outDir := t.TempDir()
	out1 := filepath.Join(outDir, "photo.webp")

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

	u.mu.Lock()
	if err := u.history.Add(imgproc.HistoryItem{
		ID:          "img-legacy/1",
		Operation:   "compress",
		Title:       "photo.webp",
		Summary:     "Saved 120 KB",
		OutputFile:  out1,
		OutputDir:   outDir,
		Outputs:     []string{out1},
		FileCount:   1,
		Status:      "done",
		CompletedAt: time.Now().UTC(),
		Meta:        map[string]string{"saved_bytes": "122880"},
	}); err != nil {
		u.mu.Unlock()
		t.Fatalf("history.Add: %v", err)
	}
	u.mu.Unlock()

	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "btn.history_toggle", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("toggle history: %v", err)
	}
	u.mu.Lock()
	if !u.historyOpen || len(u.historyItems) != 1 || u.historyItems[0].OutputFile != out1 {
		u.mu.Unlock()
		t.Fatalf("unexpected history state: open=%v items=%+v", u.historyOpen, u.historyItems)
	}
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("history tree invalid: %v", err)
	}
	if findImgNodeByID(tree.Root, "img.hist_reveal_img-legacy_1") == nil {
		t.Fatalf("expected img.hist_reveal_img-legacy_1")
	}

	// Delete via sanitized button ID.
	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "img.hist_del_img-legacy_1", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	u.mu.Lock()
	if len(u.historyItems) != 0 {
		u.mu.Unlock()
		t.Fatalf("expected 0 items after delete, got %d", len(u.historyItems))
	}
	u.mu.Unlock()

	// Cross-process sync from Global History write on disk.
	hp := filepath.Join(dataDir, "history.json")
	raw, _ := json.Marshal([]imgproc.HistoryItem{{
		ID:          "ext-img-1",
		Operation:   "strip_exif",
		Title:       "clean.jpg",
		OutputFile:  out1,
		Outputs:     []string{out1},
		CompletedAt: time.Now().UTC(),
	}})
	if err := os.WriteFile(hp, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(hp, future, future)

	_ = u.Event(context.Background(), pluginapi.UIEvent{Node: "btn.history_toggle", Kind: pluginapi.UIEventClick}, nil)
	_ = u.Event(context.Background(), pluginapi.UIEvent{Node: "btn.history_toggle", Kind: pluginapi.UIEventClick}, nil)
	u.mu.Lock()
	if len(u.historyItems) != 1 || u.historyItems[0].ID != "ext-img-1" {
		u.mu.Unlock()
		t.Fatalf("expected external entry synced, got %+v", u.historyItems)
	}
	u.mu.Unlock()

	if err := u.Event(context.Background(), pluginapi.UIEvent{Node: "img.hist_clear", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	u.mu.Lock()
	if len(u.historyItems) != 0 {
		u.mu.Unlock()
		t.Fatalf("expected 0 items after clear, got %d", len(u.historyItems))
	}
	u.mu.Unlock()
}

func TestLiveOpenFolderAndQueueRowReveal(t *testing.T) {
	dataDir := t.TempDir()
	outDir := t.TempDir()
	out1 := filepath.Join(outDir, "done.webp")

	u, err := NewLiveUI(dataDir)
	if err != nil {
		t.Fatalf("NewLiveUI: %v", err)
	}
	defer func() { _ = u.Close(context.Background()) }()

	u.mu.Lock()
	u.outDir = outDir
	u.queueExpanded = true
	u.items = []imgproc.ImageItem{{Path: out1, Name: "done.webp", Width: 100, Height: 100, SizeBytes: 1024}}
	u.itemOutcomes = map[string]batchOutcome{
		imgproc.CaseFoldPath(out1): {Status: "done", OutputPath: out1},
	}
	tree := u.buildTreeLocked()
	u.mu.Unlock()

	if err := tree.Validate(); err != nil {
		t.Fatalf("tree invalid: %v", err)
	}
	openBtn := findImgNodeByID(tree.Root, "btn.open_outdir")
	if openBtn == nil {
		t.Fatalf("expected btn.open_outdir")
	}
	obp, _ := pluginapi.DecodeProps[pluginapi.UIButtonProps](*openBtn)
	if obp.ShellAction != pluginapi.ShellActionOpenFolder || obp.ShellPath != outDir {
		t.Fatalf("unexpected btn.open_outdir props: %+v", obp)
	}
	qRev := findImgNodeByID(tree.Root, "q.reveal.0")
	if qRev == nil {
		t.Fatalf("expected q.reveal.0 on done queue row")
	}
	qbp, _ := pluginapi.DecodeProps[pluginapi.UIButtonProps](*qRev)
	if qbp.ShellAction != pluginapi.ShellActionReveal || qbp.ShellPath != out1 {
		t.Fatalf("unexpected q.reveal.0 props: %+v", qbp)
	}
}

func findImgNodeByID(n pluginapi.UINode, id string) *pluginapi.UINode {
	if n.ID == id {
		return &n
	}
	for _, ch := range n.Children {
		if found := findImgNodeByID(ch, id); found != nil {
			return found
		}
	}
	return nil
}
