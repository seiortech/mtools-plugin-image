package imgui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestLiveUIEditAllNineSubToolsValidate(t *testing.T) {
	dir := t.TempDir()
	p := writeTinyPNG(t, dir, "edit_tabs.png")
	item, err := imgproc.ProbeFile(p)
	if err != nil {
		t.Fatal(err)
	}
	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	live.mu.Lock()
	live.items = append(live.items, item)
	live.selectedIdx = 0
	live.beforeW = 640
	live.beforeH = 480
	live.afterW = 640
	live.afterH = 480
	live.mu.Unlock()

	if err := live.Event(context.Background(), pluginapi.UIEvent{
		Node:  "tab.mode",
		Kind:  pluginapi.UIEventSelect,
		Value: "edit",
	}, nil); err != nil {
		t.Fatal(err)
	}

	subTools := []string{"eraser", "brush", "fill", "text", "redact", "shape", "clone", "adjust", "watermark"}
	for _, tool := range subTools {
		if err := live.Event(context.Background(), pluginapi.UIEvent{
			Node: "edit.tool." + tool,
			Kind: pluginapi.UIEventClick,
		}, nil); err != nil {
			t.Fatalf("event edit.tool.%s: %v", tool, err)
		}
		live.mu.Lock()
		live.rev++
		tree := live.buildTreeLocked()
		live.mu.Unlock()

		if err := tree.Validate(); err != nil {
			t.Fatalf("tree.Validate() failed for sub-tool %s: %v", tool, err)
		}
		if nodes := countNodes(tree.Root); nodes > pluginapi.MaxUINodes {
			t.Fatalf("sub-tool %s exceeded MaxUINodes: %d > %d", tool, nodes, pluginapi.MaxUINodes)
		}
		if ops := countCanvasOps(tree.Root); ops > pluginapi.MaxUICanvasOps {
			t.Fatalf("sub-tool %s exceeded MaxUICanvasOps: %d > %d", tool, ops, pluginapi.MaxUICanvasOps)
		}
	}
}

func TestLiveUIEditObjectEraserTeleaUndoRedo(t *testing.T) {
	dir := t.TempDir()
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := writeTinyPNG(t, dir, "erase_me.png")
	item, err := imgproc.ProbeFile(p)
	if err != nil {
		t.Fatal(err)
	}

	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	live.mu.Lock()
	live.items = append(live.items, item)
	live.selectedIdx = 0
	live.activeTab = "edit"
	live.editTool = "eraser"
	live.editInpaintEngine = imgproc.InpaintEngineTelea
	live.beforeW = 320
	live.beforeH = 240
	live.afterW = 320
	live.afterH = 240
	live.mu.Unlock()

	if err := live.Event(context.Background(), pluginapi.UIEvent{
		Node:  "edit.canvas",
		Kind:  pluginapi.UIEventStroke,
		Value: "40,40;120,40;120,120;40,120",
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.Event(context.Background(), pluginapi.UIEvent{
		Node: "btn.edit_erase_apply",
		Kind: pluginapi.UIEventClick,
	}, nil); err != nil {
		t.Fatal(err)
	}

	live.mu.Lock()
	if got := len(live.items[0].Edits.ActiveOps()); got != 1 {
		live.mu.Unlock()
		t.Fatalf("expected 1 edit op after erase apply, got %d", got)
	}
	editsSnap := live.items[0].Edits.Clone()
	live.mu.Unlock()

	res := executePreviewJob(context.Background(), previewJobSnapshot{
		item:      item,
		activeTab: "edit",
		edits:     editsSnap,
		editLabel: "Edit & Erase",
		afterSeq:  42,
		assetsDir: assetsDir,
	})
	if res.afterAsset != "after_42.png" {
		t.Fatalf("expected after_42.png preview asset, got %+v", res)
	}
	if _, err := os.Stat(filepath.Join(assetsDir, "after_42.png")); err != nil {
		t.Fatalf("expected preview file after_42.png on disk: %v", err)
	}

	// Undo via Cmd+Z shortcut
	if err := live.Event(context.Background(), pluginapi.UIEvent{
		Node:  "root.col",
		Kind:  pluginapi.UIEventShortcut,
		Value: "Cmd+Z",
	}, nil); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	if got := len(live.items[0].Edits.ActiveOps()); got != 0 {
		live.mu.Unlock()
		t.Fatalf("expected 0 active ops after Cmd+Z undo, got %d", got)
	}
	live.mu.Unlock()

	// Redo via Cmd+Shift+Z shortcut
	if err := live.Event(context.Background(), pluginapi.UIEvent{
		Node:  "root.col",
		Kind:  pluginapi.UIEventShortcut,
		Value: "Cmd+Shift+Z",
	}, nil); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	if got := len(live.items[0].Edits.ActiveOps()); got != 1 {
		live.mu.Unlock()
		t.Fatalf("expected 1 active op after Cmd+Shift+Z redo, got %d", got)
	}
	live.mu.Unlock()
}

func TestLiveUIInpaintAIMissingModelBanner(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MTOOLS_SHARED_TOOLS_DIR", filepath.Join(dir, "empty-shared"))
	p := writeTinyPNG(t, dir, "inpaint_ai.png")
	item, err := imgproc.ProbeFile(p)
	if err != nil {
		t.Fatal(err)
	}

	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	live.mu.Lock()
	live.items = append(live.items, item)
	live.selectedIdx = 0
	live.activeTab = "edit"
	live.editTool = "eraser"
	live.editInpaintEngine = imgproc.InpaintEngineAI
	live.sharedToolsDir = filepath.Join(dir, "empty-shared")
	live.customInpaintModelPath = ""
	live.customRTPath = ""
	live.refreshInpaintAIStatusLocked()
	live.rev++
	tree := live.buildTreeLocked()
	live.mu.Unlock()

	if err := tree.Validate(); err != nil {
		t.Fatalf("tree.Validate() failed for missing inpaint model state: %v", err)
	}
	for _, id := range []string{"inpaint.ai_banner", "btn.inpaint_dl_lama", "btn.inpaint_dl_migan", "btn.inpaint_locate"} {
		if findLiveNodeByID(tree.Root, id) == nil {
			t.Fatalf("expected node %s in missing inpaint model state", id)
		}
	}
}

func TestLiveUIRemoveBGUpgradedFillModes(t *testing.T) {
	dir := t.TempDir()
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := writeTinyPNG(t, dir, "fg.png")
	bgPath := writeTinyPNG(t, dir, "bg.png")
	item, err := imgproc.ProbeFile(p)
	if err != nil {
		t.Fatal(err)
	}

	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	live.mu.Lock()
	live.items = append(live.items, item)
	live.selectedIdx = 0
	live.activeTab = "remove_bg"
	live.bgImagePath = bgPath
	live.mu.Unlock()

	for i, fill := range []string{"solid", "gradient", "image"} {
		if err := live.Event(context.Background(), pluginapi.UIEvent{
			Node:  "bg.fill",
			Kind:  pluginapi.UIEventSelect,
			Value: fill,
		}, nil); err != nil {
			t.Fatalf("bg.fill %s: %v", fill, err)
		}
		live.mu.Lock()
		live.rev++
		tree := live.buildTreeLocked()
		live.mu.Unlock()
		if err := tree.Validate(); err != nil {
			t.Fatalf("tree.Validate() failed for bg.fill=%s: %v", fill, err)
		}

		res := executePreviewJob(context.Background(), previewJobSnapshot{
			item:          item,
			activeTab:     "remove_bg",
			bgMode:        imgproc.BGRemoveCornerFlood,
			bgTolerance:   24,
			bgFill:        fill,
			bgColorHex:    "#DCE6D5",
			bgGradHex2:    "#4A5D45",
			bgGradAngle:   135,
			bgImagePath:   bgPath,
			bgImageBlur:   4,
			removeBGLabel: "Remove Background",
			afterSeq:      uint64(100 + i),
			assetsDir:     assetsDir,
		})
		if res.afterAsset == "" {
			t.Fatalf("expected non-empty preview asset for bg.fill=%s, got %+v", fill, res)
		}
	}
}

func TestLiveUIPaletteAssetCleanupOnClose(t *testing.T) {
	dir := t.TempDir()
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeAssetAtomic(assetsDir, paletteAssetName, []byte("png")); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	live.paletteAsset = paletteAssetName
	live.mu.Unlock()

	removeAssetFiles(assetsDir, []string{paletteAssetName})
	if err := live.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(assetsDir, paletteAssetName)); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, stat err=%v", paletteAssetName, err)
	}
	live.mu.Lock()
	pal := live.paletteAsset
	live.mu.Unlock()
	if pal != "" {
		t.Fatalf("expected paletteAsset cleared on Close, got %q", pal)
	}
}

func TestLiveUIComparePeekApplyEditsCalloutVisibilityRevealGuard(t *testing.T) {
	dir := t.TempDir()
	imgPath := writeTinyPNG(t, dir, "sample.png")
	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close(context.Background())

	live.mu.Lock()
	live.items = []imgproc.ImageItem{{
		Path:      imgPath,
		Name:      "sample.png",
		Format:    imgproc.FormatPNG,
		Width:     32,
		Height:    24,
		SizeBytes: 128,
	}}
	live.selectedIdx = 0
	live.viewportW = 900
	live.beforeW = 320
	live.beforeH = 240
	live.afterW = 320
	live.afterH = 240
	live.lastOutPath = "relative/path.png"
	tree := live.buildTreeLocked()
	live.mu.Unlock()

	if err := tree.Validate(); err != nil {
		t.Fatalf("initial tree.Validate: %v", err)
	}
	if findLiveNodeByID(tree.Root, "btn.reveal") != nil {
		t.Fatal("btn.reveal should not render for relative lastOutPath")
	}

	absOut := filepath.Join(dir, "out.png")
	live.mu.Lock()
	live.lastOutPath = absOut
	tree = live.buildTreeLocked()
	live.mu.Unlock()
	if findLiveNodeByID(tree.Root, "btn.reveal") == nil {
		t.Fatal("btn.reveal should render for absolute lastOutPath")
	}

	// Compare toggle + Peek Original + Apply Edits
	for _, node := range []string{"btn.compare_toggle", "btn.peek_original", "chk.apply_edits"} {
		if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: 2, Node: node, Kind: pluginapi.UIEventClick}, nil); err != nil {
			t.Fatalf("event %s: %v", node, err)
		}
	}
	live.mu.Lock()
	spec := live.buildBatchSpecLocked()
	if !spec.ApplyEdits {
		live.mu.Unlock()
		t.Fatal("expected ApplyEdits == true after chk.apply_edits")
	}
	live.activeTab = "edit"
	live.mu.Unlock()

	// Callout tool placement + layer visibility toggle
	if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: 3, Node: "edit.tool.callout", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: 4, Node: "edit.canvas", Kind: pluginapi.UIEventClick, Value: "160,120"}, nil); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	ops := live.items[0].Edits.ActiveOps()
	if len(ops) != 1 || ops[0].Kind != imgproc.EditOpCallout || ops[0].Callout == nil || ops[0].Callout.Number != 1 {
		live.mu.Unlock()
		t.Fatalf("expected callout #1 op, got %+v", ops)
	}
	opID := ops[0].ID
	live.mu.Unlock()

	if err := live.Event(context.Background(), pluginapi.UIEvent{Rev: 5, Node: "btn.edit_vis." + opID, Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	active := live.items[0].Edits.ActiveOps()
	if len(active) != 1 || !active[0].Hidden {
		live.mu.Unlock()
		t.Fatalf("expected op %s to be marked Hidden, got %+v", opID, active)
	}
	tree = live.buildTreeLocked()
	live.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("edit tree.Validate after callout+hide: %v", err)
	}
}
