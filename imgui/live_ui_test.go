package imgui

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func writeTinyPNG(t *testing.T, dir, name string) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 32, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 32; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 74, G: 93, B: 69, A: 200})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func countCanvasOps(n pluginapi.UINode) int {
	total := 0
	if n.Kind == pluginapi.UINodeCanvas {
		if props, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](n); err == nil {
			total += len(props.Ops)
		}
	}
	for _, ch := range n.Children {
		total += countCanvasOps(ch)
	}
	return total
}

func countNodes(n pluginapi.UINode) int {
	total := 1
	for _, ch := range n.Children {
		total += countNodes(ch)
	}
	return total
}

func TestLiveUIProtocolBoundsAndPagination(t *testing.T) {
	dir := t.TempDir()
	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	// Populate 600 items including a >200-char filename with control characters
	longName := strings.Repeat("verylongname_", 18) + "\n\t\x00.png"
	live.mu.Lock()
	for i := 0; i < 600; i++ {
		name := "img.png"
		if i == 0 {
			name = longName
		}
		live.items = append(live.items, imgproc.ImageItem{
			Path:      filepath.Join(dir, name),
			Name:      name,
			Format:    imgproc.FormatPNG,
			Width:     800,
			Height:    600,
			SizeBytes: 12345,
			Crop:      imgproc.DefaultCropRect(),
		})
	}
	live.fullscreenOpen = true
	live.afterTransparent = true
	live.fsAfterW = 2400
	live.fsAfterH = 1800
	live.rev++
	tree := live.buildTreeLocked()
	live.mu.Unlock()

	if err := tree.Validate(); err != nil {
		t.Fatalf("tree.Validate failed for 600 items + long filename + fullscreen: %v", err)
	}
	if nodes := countNodes(tree.Root); nodes > 350 {
		t.Fatalf("expected paginated node count <= 350, got %d", nodes)
	}
	if ops := countCanvasOps(tree.Root); ops > 450 {
		t.Fatalf("expected <= 450 total canvas ops with bounded checker, got %d", ops)
	}
}

func TestLiveUIRootViewportAndSettingsReload(t *testing.T) {
	dir := t.TempDir()
	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	_, err = live.Open(context.Background(), pluginapi.UIOpenParams{
		Tool:     "image",
		Viewport: pluginapi.UIViewport{Width: 1000, Height: 700},
		Lang:     "en",
		Theme:    "dark",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if err := live.Event(context.Background(), pluginapi.UIEvent{
		Rev:   1,
		Node:  "root",
		Kind:  pluginapi.UIEventView,
		Value: "1440x920",
	}, nil); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	if live.viewportW != 1440 || live.viewportH != 920 || live.themeMode != "dark" {
		live.mu.Unlock()
		t.Fatalf("unexpected viewport/theme: %v x %v (%s)", live.viewportW, live.viewportH, live.themeMode)
	}
	live.mu.Unlock()

	customOut := filepath.Join(dir, "custom-out")
	settingsBytes, err := json.Marshal(map[string]string{
		"output_dir":      customOut,
		"default_quality": "91",
		"preserve_icc":    "false",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), settingsBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := live.Event(context.Background(), pluginapi.UIEvent{
		Rev:  2,
		Node: "settings",
		Kind: pluginapi.UIEventChange,
	}, nil); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	if live.outDir != customOut || live.quality != 91 || live.preserveICC {
		live.mu.Unlock()
		t.Fatalf("settings reload failed: outDir=%q quality=%d preserveICC=%v", live.outDir, live.quality, live.preserveICC)
	}
	live.mu.Unlock()
}

func TestLiveUITabScopedBatchSpecs(t *testing.T) {
	dir := t.TempDir()
	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	p := writeTinyPNG(t, dir, "sample.png")
	live.mu.Lock()
	live.addPathsLocked([]string{p})
	live.targetFormat = imgproc.FormatWebP
	live.skipIfLarger = true
	live.maxSizePreset = "500kb"

	live.activeTab = "strip_exif"
	stripSpec := live.buildBatchSpecLocked()
	if stripSpec.TargetFormat != imgproc.FormatOriginal || stripSpec.SkipIfLarger || stripSpec.TargetMaxBytes != 0 || !stripSpec.StripMetadata {
		live.mu.Unlock()
		t.Fatalf("strip_exif spec leaked compress options: %+v", stripSpec)
	}

	live.activeTab = "resize_crop"
	resizeSpec := live.buildBatchSpecLocked()
	if resizeSpec.TargetFormat != imgproc.FormatOriginal || resizeSpec.SkipIfLarger || resizeSpec.TargetMaxBytes != 0 {
		live.mu.Unlock()
		t.Fatalf("resize_crop spec leaked compress options: %+v", resizeSpec)
	}

	live.activeTab = "remove_bg"
	bgSpec := live.buildBatchSpecLocked()
	if bgSpec.TargetFormat != imgproc.FormatOriginal || bgSpec.SkipIfLarger || bgSpec.TargetMaxBytes != 0 {
		live.mu.Unlock()
		t.Fatalf("remove_bg spec leaked compress options: %+v", bgSpec)
	}
	live.mu.Unlock()
}

func TestLiveUIPreviewLRUAndAssetCleanupOnClose(t *testing.T) {
	dir := t.TempDir()
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MTOOLS_UI_ASSETS", assetsDir)

	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Test LRU bound
	for i := 0; i < 20; i++ {
		live.previewLRU.Put(filepath.Join(dir, string(rune('a'+i))+".png"), image.NewNRGBA(image.Rect(0, 0, 100, 100)))
	}
	if len(live.previewLRU.items) > maxPreviewCacheEntries {
		t.Fatalf("previewLRU exceeded max entries: %d > %d", len(live.previewLRU.items), maxPreviewCacheEntries)
	}

	// Write managed files and verify Close removes them
	if err := writeAssetAtomic(assetsDir, "before_test.png", []byte("png")); err != nil {
		t.Fatal(err)
	}
	if err := writeAssetAtomic(assetsDir, "after_1.png", []byte("png")); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	live.beforeAssets.Put("p1", "before_test.png")
	live.afterSlotFile = "after_1.png"
	live.lastSession = &pluginapi.UISession{}
	live.mu.Unlock()

	// Note: UISession.AssetsDir() is empty on zero-value UISession, so also verify direct removeAssetFiles
	removeAssetFiles(assetsDir, []string{"before_test.png", "after_1.png"})
	if err := live.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(assetsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty assets dir after cleanup, got %d entries", len(entries))
	}
}

func TestLiveUIAIPreviewMissingModel(t *testing.T) {
	dir := t.TempDir()
	p := writeTinyPNG(t, dir, "ai.png")
	item, err := imgproc.ProbeFile(p)
	if err != nil {
		t.Fatal(err)
	}
	res := executePreviewJob(context.Background(), previewJobSnapshot{
		item:            item,
		activeTab:       "remove_bg",
		bgMode:          imgproc.BGRemoveAISubject,
		bgFill:          "transparent",
		dataDir:         dir,
		sharedToolsDir:  dir,
		customModelPath: filepath.Join(dir, "nonexistent.onnx"),
		removeBGLabel:   "Remove Background",
	})
	if !res.reuseBeforeForAfter || res.afterSummary != "AI Model Required" {
		t.Fatalf("expected AI Model Required summary without CornerFlood fallback, got %+v", res)
	}

	// Verify progress throttle skips bursts within 100ms
	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()
	live.renderThrottled(nil, false)
	first := live.lastProgressRender
	live.renderThrottled(nil, false)
	if live.lastProgressRender != first {
		t.Fatalf("expected second unforced renderThrottled within 100ms to be skipped")
	}
	time.Sleep(110 * time.Millisecond)
	live.renderThrottled(nil, false)
	if !live.lastProgressRender.After(first) {
		t.Fatalf("expected renderThrottled after 110ms to advance timestamp")
	}
}

func TestLiveUISettingsReloadClearsCustomPathsAndPartialAIBanner(t *testing.T) {
	tempInitDir := t.TempDir()
	pluginDataDir := t.TempDir()
	sharedDir := t.TempDir()

	modelFile := filepath.Join(sharedDir, "u2netp.onnx")
	if err := os.WriteFile(modelFile, []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}

	live, err := NewLiveUI(tempInitDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	// Open with SettingPluginDataDir and a bad customModelPath override.
	tree, err := live.Open(context.Background(), pluginapi.UIOpenParams{
		Tool:     "image",
		Viewport: pluginapi.UIViewport{Width: 1100, Height: 760},
		Lang:     "en",
		Settings: map[string]string{
			pluginapi.SettingPluginDataDir:  pluginDataDir,
			pluginapi.SettingSharedToolsDir: sharedDir,
			"ai_model_path":                 filepath.Join(sharedDir, "missing.onnx"),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = tree

	// Clear ai_model_path on disk in pluginDataDir/settings.json and send settings change event.
	if err := os.WriteFile(filepath.Join(pluginDataDir, "settings.json"), []byte(`{"ai_model_path":"","onnx_runtime_path":""}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := live.Event(context.Background(), pluginapi.UIEvent{
		Node: "settings",
		Kind: pluginapi.UIEventChange,
	}, nil); err != nil {
		t.Fatal(err)
	}

	live.mu.Lock()
	defer live.mu.Unlock()
	if live.dataDir != pluginDataDir {
		t.Fatalf("expected dataDir=%q, got %q", pluginDataDir, live.dataDir)
	}
	if live.customModelPath != "" || live.customRTPath != "" {
		t.Fatalf("expected cleared custom paths, got model=%q rt=%q", live.customModelPath, live.customRTPath)
	}
	if !live.aiModelFound || live.aiRuntimeFound || live.aiModelReady {
		t.Fatalf("expected partial AI state (modelFound=true, runtimeFound=false, ready=false), got model=%v rt=%v ready=%v",
			live.aiModelFound, live.aiRuntimeFound, live.aiModelReady)
	}
	live.activeTab = "remove_bg"
	live.bgMode = imgproc.BGRemoveAISubject
	tree2 := live.buildTreeLocked()
	if err := tree2.Validate(); err != nil {
		t.Fatalf("Validate partial AI tree: %v", err)
	}
	if findLiveNodeByID(tree2.Root, "btn.ai_locate_runtime") == nil {
		t.Fatalf("expected btn.ai_locate_runtime when runtime is missing")
	}
}

func TestLiveUIAIPreviewInvalidModel(t *testing.T) {
	dir := t.TempDir()
	p := writeTinyPNG(t, dir, "ai.png")
	item, err := imgproc.ProbeFile(p)
	if err != nil {
		t.Fatal(err)
	}
	badModel := filepath.Join(dir, "bad.onnx")
	if err := os.WriteFile(badModel, []byte("not-onnx"), 0o644); err != nil {
		t.Fatal(err)
	}
	dummyRT := filepath.Join(dir, "libonnxruntime.dylib")
	if err := os.WriteFile(dummyRT, []byte("dummy"), 0o755); err != nil {
		t.Fatal(err)
	}

	res := executePreviewJob(context.Background(), previewJobSnapshot{
		item:            item,
		activeTab:       "remove_bg",
		bgMode:          imgproc.BGRemoveAISubject,
		bgFill:          "transparent",
		dataDir:         dir,
		sharedToolsDir:  dir,
		customModelPath: badModel,
		customRTPath:    dummyRT,
		removeBGLabel:   "Remove Background",
	})
	if !res.reuseBeforeForAfter || res.afterSummary != "Invalid AI model" {
		t.Fatalf("expected Invalid AI model summary, got %+v", res)
	}

	live, err := NewLiveUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close(context.Background()) }()

	live.mu.Lock()
	live.items = append(live.items, item)
	live.selectedIdx = 0
	live.afterSummary = strings.Repeat("err\n\t\x00", 80)
	live.fullscreenOpen = true
	live.rev++
	tree := live.buildTreeLocked()
	live.mu.Unlock()

	if err := tree.Validate(); err != nil {
		t.Fatalf("tree.Validate failed with unsanitized afterSummary: %v", err)
	}
}

func findLiveNodeByID(n pluginapi.UINode, id string) *pluginapi.UINode {
	if n.ID == id {
		return &n
	}
	for _, ch := range n.Children {
		if found := findLiveNodeByID(ch, id); found != nil {
			return found
		}
	}
	return nil
}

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

func TestLiveUILocaleParity(t *testing.T) {
	load := func(path string) map[string]string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var doc struct {
			Strings map[string]string `json:"strings"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		return doc.Strings
	}
	en := load(filepath.Join("locales", "en.json"))
	id := load(filepath.Join("locales", "id.json"))
	for k := range en {
		if _, ok := id[k]; !ok {
			t.Errorf("locale id.json missing key %q", k)
		}
	}
	for k := range id {
		if _, ok := en[k]; !ok {
			t.Errorf("locale id.json has extra key %q not in en.json", k)
		}
	}
}

func TestLiveUIAllTranslationKeysExist(t *testing.T) {
	load := func(path string) map[string]string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var doc struct {
			Strings map[string]string `json:"strings"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		return doc.Strings
	}
	en := load(filepath.Join("locales", "en.json"))
	id := load(filepath.Join("locales", "id.json"))

	re := regexp.MustCompile(`\bu\.t\("([^"]+)"`)
	goFiles, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range goFiles {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			key := m[1]
			if _, ok := en[key]; !ok {
				t.Errorf("%s references missing en.json key %q", f, key)
			}
			if _, ok := id[key]; !ok {
				t.Errorf("%s references missing id.json key %q", f, key)
			}
		}
	}
}

func TestLiveUIStatusBoxWCAGContrast(t *testing.T) {
	for _, tone := range []string{"danger", "success", "accent"} {
		box := statusBox("test.box", tone, "Error: sample")
		if err := (pluginapi.UITree{Rev: 1, Root: box}).Validate(); err != nil {
			t.Fatalf("statusBox(%q) Validate: %v", tone, err)
		}
		cp, err := pluginapi.DecodeProps[pluginapi.UIContainerProps](box)
		if err != nil {
			t.Fatal(err)
		}
		if cp.Surface != "paper" || cp.BorderToken != tone || cp.BorderSides != [4]int{0, 0, 2, 4} {
			t.Fatalf("unexpected statusBox container props for %q: %+v", tone, cp)
		}
		if len(box.Children) != 1 {
			t.Fatalf("expected 1 child in statusBox, got %d", len(box.Children))
		}
		tp, err := pluginapi.DecodeProps[pluginapi.UITextProps](box.Children[0])
		if err != nil {
			t.Fatal(err)
		}
		if tp.Variant != "" {
			t.Fatalf("expected default Ink text (Variant == \"\"), got %q on paper", tp.Variant)
		}
	}
}

func findTestNode(root pluginapi.UINode, id string) *pluginapi.UINode {
	if root.ID == id {
		return &root
	}
	for _, ch := range root.Children {
		if found := findTestNode(ch, id); found != nil {
			return found
		}
	}
	return nil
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
	if findTestNode(tree.Root, "btn.reveal") != nil {
		t.Fatal("btn.reveal should not render for relative lastOutPath")
	}

	absOut := filepath.Join(dir, "out.png")
	live.mu.Lock()
	live.lastOutPath = absOut
	tree = live.buildTreeLocked()
	live.mu.Unlock()
	if findTestNode(tree.Root, "btn.reveal") == nil {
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
	if findTestNode(tree.Root, "prompt.quick_key_card") != nil {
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
	dlgNode := findTestNode(tree.Root, "prompt.profiles_dialog")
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
	closeNode := findTestNode(tree.Root, "btn.profiles_close")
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
	if findTestNode(tree.Root, "btn.profiles_switch_cf") == nil {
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
	fsDlg := findTestNode(tree.Root, "fullscreen.dialog")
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
	warnDlg := findTestNode(warnTree.Root, "prompt.local_warn_dialog")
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
	if findTestNode(listTree.Root, "profiles.custom_list") == nil || findTestNode(listTree.Root, "profiles.custom_form") != nil {
		t.Fatal("expected Custom API tab to show list only when custom profiles exist")
	}
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 19, Node: "btn.profiles_new_api", Kind: pluginapi.UIEventClick}, nil)
	live.mu.Lock()
	formTree := live.buildTreeLocked()
	live.mu.Unlock()
	if findTestNode(formTree.Root, "profiles.custom_form") == nil || findTestNode(formTree.Root, "btn.profiles_custom_back") == nil {
		t.Fatal("expected Custom API form with Back button after clicking + New Custom API")
	}
	_ = live.Event(context.Background(), pluginapi.UIEvent{Rev: 20, Node: "btn.profiles_custom_back", Kind: pluginapi.UIEventClick}, nil)
	live.mu.Lock()
	backTree := live.buildTreeLocked()
	live.mu.Unlock()
	if findTestNode(backTree.Root, "profiles.custom_list") == nil {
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
			if findTestNode(tree.Root, "btn.reveal") != nil {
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
		btn := findTestNode(tree.Root, "btn.reveal")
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
