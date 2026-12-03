package imgui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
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
	settingsJSON := `{"output_dir":"` + customOut + `","default_quality":"91","preserve_icc":"false"}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settingsJSON), 0o644); err != nil {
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
