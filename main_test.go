package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-image/imgui"
	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestVersionMatchesManifest(t *testing.T) {
	mData, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var m pluginapi.Manifest
	if err := json.Unmarshal(mData, &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if _, err := pluginapi.CompareVersions(m.Version, m.Version); err != nil {
		t.Fatalf("manifest version %q invalid: %v", m.Version, err)
	}
	if m.Version != pluginVersion {
		t.Fatalf("pluginVersion = %q, want manifest.json version %q", pluginVersion, m.Version)
	}
}

func writeSamplePNG(t *testing.T, dir, name string) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 48, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 48; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 107, G: 128, B: 100, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	return p
}

func TestImageServerRunAndInspect(t *testing.T) {
	dir := t.TempDir()
	inPath := writeSamplePNG(t, dir, "sample.png")
	outDir := filepath.Join(dir, "out")

	srv := &imageServer{dataDir: dir}
	insp, err := srv.Inspect(context.Background(), pluginapi.InspectParams{
		Tool:   "image_studio",
		Inputs: map[string][]string{"files": {inPath}},
	})
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if insp.Preview == nil || len(insp.Preview.Meta) == 0 {
		t.Fatalf("expected non-empty inspect preview metadata, got %+v", insp)
	}

	res, err := srv.Run(context.Background(), pluginapi.RunParams{
		JobID:  "job-1",
		Tool:   "image_studio",
		Action: "compress",
		Inputs: map[string][]string{
			"files":      {inPath},
			"format":     {"webp"},
			"quality":    {"80"},
			"output_dir": {outDir},
		},
	}, func(pluginapi.Progress) error { return nil })
	if err != nil {
		t.Fatalf("Run(compress): %v", err)
	}
	if len(res.Outputs) != 1 {
		t.Fatalf("expected 1 output, got %v", res.Outputs)
	}
	if _, err := os.Stat(res.Outputs[0]); err != nil {
		t.Fatalf("missing output file %s: %v", res.Outputs[0], err)
	}

	// Declarative input_files + strip_exif + u2net helper key parity
	insp2, err := srv.Inspect(context.Background(), pluginapi.InspectParams{
		Tool:   "image",
		Inputs: map[string][]string{"input_files": {inPath}},
	})
	if err != nil {
		t.Fatalf("Inspect(input_files): %v", err)
	}
	if _, ok := insp2.HelperStatus["u2net"]; !ok {
		t.Fatalf("expected helper status under key 'u2net', got %+v", insp2.HelperStatus)
	}
	stripDir := filepath.Join(dir, "strip-out")
	resStrip, err := srv.Run(context.Background(), pluginapi.RunParams{
		JobID:  "job-2",
		Tool:   "image",
		Action: "strip_exif",
		Inputs: map[string][]string{
			"input_files": {inPath},
			"output_dir":  {stripDir},
		},
	}, func(pluginapi.Progress) error { return nil })
	if err != nil || len(resStrip.Outputs) != 1 || filepath.Ext(resStrip.Outputs[0]) != ".png" {
		t.Fatalf("Run(strip_exif): err=%v res=%+v", err, resStrip)
	}

	// Partial AI component status in Inspect (model present, runtime missing -> Found=false with model filename in Message)
	sharedDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(sharedDir, "u2netp.onnx"), []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}
	inspPartial, err := srv.Inspect(context.Background(), pluginapi.InspectParams{
		Tool: "image",
		Settings: map[string]string{
			pluginapi.SettingSharedToolsDir: sharedDir,
		},
	})
	if err != nil {
		t.Fatalf("Inspect(partial AI): %v", err)
	}
	st := inspPartial.HelperStatus["u2net"]
	if st.Found || !strings.Contains(st.Message, "u2netp.onnx") || !strings.Contains(st.Message, "ONNX Runtime") {
		t.Fatalf("unexpected partial u2net HelperStatus: %+v", st)
	}

	// When both exist, Found=true
	rtName, err := imgproc.PlatformONNXRuntimeLibraryName()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, rtName), []byte("rt"), 0o755); err != nil {
		t.Fatal(err)
	}
	inspReady, err := srv.Inspect(context.Background(), pluginapi.InspectParams{
		Tool: "image",
		Settings: map[string]string{
			pluginapi.SettingSharedToolsDir: sharedDir,
		},
	})
	if err != nil {
		t.Fatalf("Inspect(ready AI): %v", err)
	}
	if !inspReady.HelperStatus["u2net"].Found {
		t.Fatalf("expected u2net Found=true when both model and runtime exist, got %+v", inspReady.HelperStatus["u2net"])
	}
}

func TestManifestAndSurfacesSchemaValid(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rawManifest, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var m pluginapi.Manifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}
	m.Platform = runtime.GOOS + "-" + runtime.GOARCH
	m.Publisher.PublicKey = base64.StdEncoding.EncodeToString(pub)
	m.Files = map[string]pluginapi.FileInfo{
		m.Entry.Path: {
			SHA256:     strings.Repeat("a", 64),
			Size:       1024,
			Executable: true,
		},
		pluginapi.SurfaceFile: {
			SHA256: strings.Repeat("b", 64),
			Size:   1024,
		},
	}
	rawSurfaces, err := os.ReadFile("surfaces.json")
	if err != nil {
		t.Fatalf("read surfaces.json: %v", err)
	}
	doc, err := pluginapi.DecodeSurfaces(rawSurfaces, m)
	if err != nil {
		t.Fatalf("DecodeSurfaces(surfaces.json): %v", err)
	}
	var hasFetchModel, hasFetchRT bool
	for _, a := range doc.Tools[0].Actions {
		if a.ID == "fetch_ai_model" {
			hasFetchModel = true
		}
		if a.ID == "fetch_onnxruntime_lib" {
			hasFetchRT = true
		}
	}
	if !hasFetchModel || !hasFetchRT {
		t.Fatalf("expected fetch_ai_model and fetch_onnxruntime_lib actions, got model=%v rt=%v", hasFetchModel, hasFetchRT)
	}
}

type logLiveUI struct {
	inner pluginapi.LiveUI
	t     *testing.T
}

func (l logLiveUI) Open(ctx context.Context, p pluginapi.UIOpenParams, s *pluginapi.UISession) (pluginapi.UITree, error) {
	return l.inner.Open(ctx, p, s)
}

func (l logLiveUI) Event(ctx context.Context, ev pluginapi.UIEvent, s *pluginapi.UISession) error {
	err := l.inner.Event(ctx, ev, s)
	l.t.Logf("live.Event(%s, %s) -> err=%v", ev.Node, ev.Value, err)
	return err
}

func TestServeLiveRoundtripAndTabs(t *testing.T) {
	dir := t.TempDir()
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	t.Setenv("MTOOLS_UI_ASSETS", assetsDir)
	inPath := writeSamplePNG(t, dir, "ui_sample.png")
	inPath2 := writeSamplePNG(t, dir, "ui_sample_2.png")

	live, err := imgui.NewLiveUI(dir)
	if err != nil {
		t.Fatalf("NewLiveUI: %v", err)
	}
	identity := pluginapi.InitializeResult{
		Protocol: pluginapi.Protocol,
		PluginID: "com.mtools.image",
		Version:  pluginVersion,
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		defer outW.Close()
		done <- pluginapi.ServeLive(ctx, inR, outW, identity, &imageServer{dataDir: dir}, logLiveUI{inner: live, t: t})
	}()

	br := bufio.NewReader(outR)
	type readMsg struct {
		msg pluginapi.Message
		err error
	}
	outMsgs := make(chan readMsg, 64)
	go func() {
		for {
			m, err := pluginapi.ReadMessage(br)
			outMsgs <- readMsg{msg: m, err: err}
			if err != nil {
				return
			}
		}
	}()

	send := func(id uint64, method string, params any) {
		raw, _ := json.Marshal(params)
		msg := pluginapi.Message{
			JSONRPC: "2.0",
			ID:      id,
			Method:  method,
			Params:  raw,
		}
		if err := pluginapi.WriteMessage(inW, msg); err != nil {
			t.Fatalf("WriteMessage(%s): %v", method, err)
		}
	}

	readTreeOrResp := func() pluginapi.Message {
		select {
		case rm := <-outMsgs:
			if rm.err != nil {
				select {
				case serr := <-done:
					t.Fatalf("ReadMessage: %v (ServeLive exited with: %v)", rm.err, serr)
				default:
					t.Fatalf("ReadMessage: %v", rm.err)
				}
			}
			return rm.msg
		case <-ctx.Done():
			t.Fatalf("ReadMessage: %v", ctx.Err())
			return pluginapi.Message{}
		}
	}

	send(1, "initialize", pluginapi.InitializeParams{
		Protocol: pluginapi.Protocol,
		PluginID: "com.mtools.image",
		Version:  pluginVersion,
	})
	initResp := readTreeOrResp()
	if initResp.Error != nil {
		t.Fatalf("initialize error: %+v", initResp.Error)
	}

	send(2, pluginapi.MethodUIOpen, pluginapi.UIOpenParams{
		Tool:     "image_studio",
		Viewport: pluginapi.UIViewport{Width: 1100, Height: 760},
		Lang:     "en",
	})
	openResp := readTreeOrResp()
	if openResp.Error != nil {
		t.Fatalf("ui.open error: %+v", openResp.Error)
	}
	var tree pluginapi.UITree
	if err := json.Unmarshal(openResp.Result, &tree); err != nil {
		t.Fatalf("unmarshal ui.open tree: %v", err)
	}
	if err := tree.Validate(); err != nil {
		t.Fatalf("Validate(open): %v", err)
	}
	if findNode(tree.Root, "empty.state") == nil {
		t.Fatalf("expected empty.state on initial open")
	}
	if findNode(tree.Root, "compress.mode") == nil || findNode(tree.Root, "compress.format") == nil {
		t.Fatalf("expected compress.mode and compress.format in right sidebar on initial open")
	}
	if sp := findNode(tree.Root, "main.split"); sp == nil {
		t.Fatalf("expected main.split on initial open")
	} else {
		props, perr := pluginapi.DecodeProps[pluginapi.UISplitProps](*sp)
		if perr != nil || props.Size < 280 {
			t.Fatalf("expected main.split Size >= 280 DIP, got %+v (err=%v)", props, perr)
		}
	}

	// Add 2 images via picker event (UIEvent is a notification: ID == 0)
	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:   tree.Rev,
		Node:  "empty.state",
		Kind:  pluginapi.UIEventChange,
		Value: inPath + "\n" + inPath2,
	})
	readNextTree := func() pluginapi.UITree {
		m := readTreeOrResp()
		if m.Method != pluginapi.MethodUITree {
			t.Fatalf("expected ui.tree, got %q (err=%+v)", m.Method, m.Error)
		}
		var t2 pluginapi.UITree
		if err := json.Unmarshal(m.Params, &t2); err != nil {
			t.Fatalf("unmarshal ui.tree: %v", err)
		}
		if err := t2.Validate(); err != nil {
			t.Fatalf("Validate(ui.tree): %v", err)
		}
		return t2
	}
	readTreeUntil := func(desc string, pred func(pluginapi.UITree) bool) pluginapi.UITree {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			t2 := readNextTree()
			tree = t2
			if pred(t2) {
				return t2
			}
		}
		t.Fatalf("timed out waiting for %s", desc)
		return pluginapi.UITree{}
	}

	tree = readTreeUntil("stepper and stage.scroll after add", func(t2 pluginapi.UITree) bool {
		return findNode(t2.Root, "btn.prev_image") != nil &&
			findNode(t2.Root, "btn.next_image") != nil &&
			findNode(t2.Root, "stage.scroll") != nil &&
			findNode(t2.Root, "queue.select.0") != nil &&
			findNode(t2.Root, "queue.select.1") != nil
	})
	initCanvas := findNode(tree.Root, "preview.before.canvas")
	if initCanvas == nil {
		t.Fatalf("expected preview.before.canvas after add")
	}
	initProps, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](*initCanvas)
	if err != nil {
		t.Fatalf("DecodeProps(preview.before.canvas): %v", err)
	}
	initialW := initProps.Width

	// Resize stage via stage.scroll UIEventScroll and verify preview canvases expand
	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:   tree.Rev,
		Node:  "stage.scroll",
		Kind:  pluginapi.UIEventScroll,
		Value: "0,0,1200,800",
	})
	var fitW int
	tree = readTreeUntil("enlarged preview canvas on 1200x800 stage", func(t2 pluginapi.UITree) bool {
		bc := findNode(t2.Root, "preview.before.canvas")
		if bc == nil {
			return false
		}
		bp, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](*bc)
		if err != nil || bp.Width <= initialW {
			return false
		}
		fitW = bp.Width
		return true
	})

	// Zoom in and reset back to Fit
	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:  tree.Rev,
		Node: "btn.zoom_in",
		Kind: pluginapi.UIEventClick,
	})
	tree = readTreeUntil("zoomed preview canvas width > fitW", func(t2 pluginapi.UITree) bool {
		bc := findNode(t2.Root, "preview.before.canvas")
		if bc == nil {
			return false
		}
		bp, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](*bc)
		return err == nil && bp.Width > fitW
	})
	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:  tree.Rev,
		Node: "btn.zoom_fit",
		Kind: pluginapi.UIEventClick,
	})
	tree = readTreeUntil("zoom reset to fitW", func(t2 pluginapi.UITree) bool {
		bc := findNode(t2.Root, "preview.before.canvas")
		if bc == nil {
			return false
		}
		bp, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](*bc)
		return err == nil && bp.Width == fitW
	})

	// Rapid slider.quality updates complete with async estimate without blocking
	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:   tree.Rev,
		Node:  "slider.quality",
		Kind:  pluginapi.UIEventChange,
		Value: "65",
	})
	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:   tree.Rev,
		Node:  "slider.quality",
		Kind:  pluginapi.UIEventChange,
		Value: "50",
	})
	tree = readTreeUntil("async compress estimate for Q50%", func(t2 pluginapi.UITree) bool {
		meta := findNode(t2.Root, "preview.after.meta")
		if meta == nil {
			return false
		}
		tp, err := pluginapi.DecodeProps[pluginapi.UITextProps](*meta)
		if err != nil {
			return false
		}
		t.Logf("preview.after.meta: %q (rev=%d)", tp.Text, t2.Rev)
		return strings.Contains(tp.Text, "Q50%") && (strings.Contains(tp.Text, " KB") || strings.Contains(tp.Text, " B"))
	})

	// Step to next image
	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:  tree.Rev,
		Node: "btn.next_image",
		Kind: pluginapi.UIEventClick,
	})
	tree = readTreeUntil("lbl.image_pos == 2 / 2", func(t2 pluginapi.UITree) bool {
		posNode := findNode(t2.Root, "lbl.image_pos")
		if posNode == nil {
			return false
		}
		tp, err := pluginapi.DecodeProps[pluginapi.UITextProps](*posNode)
		return err == nil && tp.Text == "2 / 2"
	})

	// Switch across all 4 tabs and validate side-by-side L/R previews
	for _, tab := range []string{"resize_crop", "strip_exif", "remove_bg", "compress"} {
		t.Logf("sending tab=%s rev=%d", tab, tree.Rev)
		send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
			Rev:   tree.Rev,
			Node:  "tab.mode",
			Kind:  pluginapi.UIEventSelect,
			Value: tab,
		})
		tree = readTreeUntil("tab "+tab+" canvases", func(t2 pluginapi.UITree) bool {
			if findNode(t2.Root, "preview.after.canvas") == nil {
				return false
			}
			beforeCanvas := findNode(t2.Root, "preview.before.canvas")
			if beforeCanvas == nil {
				return false
			}
			if tab == "resize_crop" && findNode(*beforeCanvas, "crop.box") == nil {
				return false
			}
			return true
		})
	}

	// Fullscreen view: After only -> Before only -> Both (After & Before) -> zoom -> close
	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:  tree.Rev,
		Node: "btn.fullscreen_after",
		Kind: pluginapi.UIEventClick,
	})
	tree = readTreeUntil("fullscreen after only", func(t2 pluginapi.UITree) bool {
		return findNode(t2.Root, "fullscreen.dialog") != nil &&
			findNode(t2.Root, "fullscreen.after.canvas") != nil &&
			findNode(t2.Root, "fullscreen.before.canvas") == nil
	})

	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:  tree.Rev,
		Node: "btn.fs_mode_before",
		Kind: pluginapi.UIEventClick,
	})
	tree = readTreeUntil("fullscreen before only", func(t2 pluginapi.UITree) bool {
		return findNode(t2.Root, "fullscreen.dialog") != nil &&
			findNode(t2.Root, "fullscreen.before.canvas") != nil &&
			findNode(t2.Root, "fullscreen.after.canvas") == nil
	})

	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:  tree.Rev,
		Node: "btn.fs_mode_both",
		Kind: pluginapi.UIEventClick,
	})
	tree = readTreeUntil("fullscreen both after and before", func(t2 pluginapi.UITree) bool {
		return findNode(t2.Root, "fullscreen.dialog") != nil &&
			findNode(t2.Root, "fullscreen.after.canvas") != nil &&
			findNode(t2.Root, "fullscreen.before.canvas") != nil
	})

	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:   tree.Rev,
		Node:  "fullscreen.scroll",
		Kind:  pluginapi.UIEventScroll,
		Value: "0,0,1400,900",
	})
	var fsFitW int
	tree = readTreeUntil("fullscreen scroll viewport sizing", func(t2 pluginapi.UITree) bool {
		bc := findNode(t2.Root, "fullscreen.before.canvas")
		if bc == nil {
			return false
		}
		bp, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](*bc)
		if err != nil || bp.Width <= 0 {
			return false
		}
		fsFitW = bp.Width
		return true
	})

	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:  tree.Rev,
		Node: "btn.fs_zoom_in",
		Kind: pluginapi.UIEventClick,
	})
	tree = readTreeUntil("fullscreen zoom in > fsFitW", func(t2 pluginapi.UITree) bool {
		bc := findNode(t2.Root, "fullscreen.before.canvas")
		if bc == nil {
			return false
		}
		bp, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](*bc)
		return err == nil && bp.Width > fsFitW
	})

	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:  tree.Rev,
		Node: "btn.fs_zoom_fit",
		Kind: pluginapi.UIEventClick,
	})
	tree = readTreeUntil("fullscreen zoom reset == fsFitW", func(t2 pluginapi.UITree) bool {
		bc := findNode(t2.Root, "fullscreen.before.canvas")
		if bc == nil {
			return false
		}
		bp, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](*bc)
		return err == nil && bp.Width == fsFitW
	})

	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:  tree.Rev,
		Node: "fullscreen.dialog",
		Kind: pluginapi.UIEventClose,
	})
	tree = readTreeUntil("fullscreen dialog closed", func(t2 pluginapi.UITree) bool {
		return findNode(t2.Root, "fullscreen.dialog") == nil
	})

	send(0, pluginapi.MethodUIClose, pluginapi.UICloseParams{Tool: "image"})
	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatalf("ServeLive returned error: %v", err)
	}
}

func findNode(n pluginapi.UINode, id string) *pluginapi.UINode {
	if n.ID == id {
		return &n
	}
	for _, ch := range n.Children {
		if found := findNode(ch, id); found != nil {
			return found
		}
	}
	return nil
}

func TestRunnerUnknownActionAndResizePercent(t *testing.T) {
	dir := t.TempDir()
	inPath := writeSamplePNG(t, dir, "pct.png")
	outDir := filepath.Join(dir, "out")

	srv := &imageServer{dataDir: dir}
	if _, err := srv.Run(context.Background(), pluginapi.RunParams{
		JobID:  "job-unknown",
		Tool:   "image_studio",
		Action: "unknown_action_xyz",
	}, func(pluginapi.Progress) error { return nil }); err == nil {
		t.Fatal("expected error for unknown action")
	}

	res, err := srv.Run(context.Background(), pluginapi.RunParams{
		JobID:  "job-pct",
		Tool:   "image_studio",
		Action: "resize_crop",
		Inputs: map[string][]string{
			"files":      {inPath},
			"mode":       {"percent"},
			"percent":    {"50"},
			"output_dir": {outDir},
		},
	}, func(pluginapi.Progress) error { return nil })
	if err != nil {
		t.Fatalf("resize percent action: %v", err)
	}
	if len(res.Outputs) != 1 {
		t.Fatalf("expected 1 resize output, got %+v", res)
	}
}
