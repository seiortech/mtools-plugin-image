package imgproc

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func makeEditorTestImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 200, G: 210, B: 220, A: 255})
		}
	}
	return img
}

func TestEditStackUndoRedoAndRemove(t *testing.T) {
	var st EditStack
	st.Push(EditOp{ID: "op1", Kind: EditOpBrush, Label: "Brush 1"})
	st.Push(EditOp{ID: "op2", Kind: EditOpText, Label: "Text 1", Text: &TextOp{Text: "Hello"}})
	if !st.CanUndo() || st.CanRedo() || len(st.ActiveOps()) != 2 {
		t.Fatalf("unexpected stack state: cursor=%d len=%d", st.Cursor, len(st.Ops))
	}
	if !st.Undo() || len(st.ActiveOps()) != 1 || !st.CanRedo() {
		t.Fatalf("undo failed")
	}
	if !st.Redo() || len(st.ActiveOps()) != 2 {
		t.Fatalf("redo failed")
	}
	if !st.Undo() {
		t.Fatalf("undo failed")
	}
	// Pushing after undo truncates redo tail.
	st.Push(EditOp{ID: "op3", Kind: EditOpShape, Label: "Arrow"})
	if st.CanRedo() || len(st.ActiveOps()) != 2 || st.ActiveOps()[1].ID != "op3" {
		t.Fatalf("push after undo did not truncate redo tail")
	}
	if !st.RemoveByID("op1") || len(st.ActiveOps()) != 1 || st.ActiveOps()[0].ID != "op3" {
		t.Fatalf("RemoveByID failed")
	}
}

func TestApplyEditStackAllTools(t *testing.T) {
	src := makeEditorTestImage(120, 120)
	var stack EditStack

	// 1. Brush Paint + Restore
	stack.Push(EditOp{
		ID:   "b1",
		Kind: EditOpBrush,
		Brush: &BrushOp{
			Mode:         BrushPaint,
			Points:       []PointNorm{{X: 0.2, Y: 0.2}, {X: 0.3, Y: 0.2}},
			DiameterFrac: 0.1,
			ColorHex:     "#D93829",
			Opacity:      1.0,
		},
	})
	stack.Push(EditOp{
		ID:   "b2",
		Kind: EditOpBrush,
		Brush: &BrushOp{
			Mode:         BrushEraseRestore,
			Points:       []PointNorm{{X: 0.2, Y: 0.2}},
			DiameterFrac: 0.12,
			Opacity:      1.0,
		},
	})

	// 2. Shape (Arrow & Rect)
	stack.Push(EditOp{
		ID:   "s1",
		Kind: EditOpShape,
		Shape: &ShapeOp{
			Kind:       ShapeRect,
			Start:      PointNorm{X: 0.5, Y: 0.1},
			End:        PointNorm{X: 0.8, Y: 0.3},
			ColorHex:   "#1432B4",
			StrokeFrac: 0.03,
			Filled:     true,
			Opacity:    1.0,
		},
	})

	// 3. Privacy Redact (Pixelate box)
	stack.Push(EditOp{
		ID:   "r1",
		Kind: EditOpRedact,
		Redact: &RedactOp{
			Mode:     RedactPixelate,
			Rect:     &RectNorm{X: 0.1, Y: 0.6, W: 0.3, H: 0.3},
			Strength: 12,
		},
	})

	// 4. Vector Text with caption box
	stack.Push(EditOp{
		ID:   "t1",
		Kind: EditOpText,
		Text: &TextOp{
			Text:            "CONFIDENTIAL",
			Rect:            RectNorm{X: 0.1, Y: 0.4, W: 0.8, H: 0.18},
			ColorHex:        "#FFFFFF",
			BgColorHex:      "#1F2822",
			OutlineColorHex: "#000000",
			FontStyle:       FontBold,
			FontSizeFrac:    0.12,
			Opacity:         1.0,
		},
	})

	// 5. Watermark
	stack.Watermark = WatermarkSpec{
		Enabled:   true,
		Kind:      "text",
		Text:      "mtools",
		Placement: "tiled",
		Scale:     0.12,
		Opacity:   0.4,
		ColorHex:  "#1F2822",
	}

	out, err := ApplyEditStack(context.Background(), src, stack, InpaintAISpec{})
	if err != nil {
		t.Fatalf("ApplyEditStack failed: %v", err)
	}
	// Restore brush at (0.2, 0.2) -> (24, 24) should restore original RGB (200,210,220).
	restored := out.NRGBAAt(24, 24)
	if restored.R < 180 || restored.G < 180 {
		t.Fatalf("expected BrushEraseRestore to restore original pixel, got %+v", restored)
	}
	// Filled blue rect at (0.65, 0.2) -> (78, 24) should be blue.
	rectPx := out.NRGBAAt(78, 24)
	if rectPx.B < 150 || rectPx.R > 60 {
		t.Fatalf("expected blue filled rect pixel, got %+v", rectPx)
	}
}

func TestCompositeBackgroundWithSpecAndBatchEdit(t *testing.T) {
	// Transparent foreground center pixel opaque, corner transparent.
	fg := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	fg.SetNRGBA(20, 20, color.NRGBA{R: 10, G: 20, B: 30, A: 255})

	solidImg, err := CompositeBackgroundWithSpec(context.Background(), fg, BGRemoveSpec{
		BgFill:     "solid",
		BgColorHex: "#FF0000",
	})
	if err != nil {
		t.Fatalf("solid composite failed: %v", err)
	}
	r, g, b, a := solidImg.At(0, 0).RGBA()
	if r>>8 != 255 || g>>8 != 0 || b>>8 != 0 || a>>8 != 255 {
		t.Fatalf("expected red corner, got (%d,%d,%d,%d)", r>>8, g>>8, b>>8, a>>8)
	}

	gradImg, err := CompositeBackgroundWithSpec(context.Background(), fg, BGRemoveSpec{
		BgFill:      "gradient",
		BgColorHex:  "#000000",
		BgGradHex2:  "#FFFFFF",
		BgGradAngle: 0,
	})
	if err != nil {
		t.Fatalf("gradient composite failed: %v", err)
	}
	r0, _, _, _ := gradImg.At(0, 0).RGBA()
	r1, _, _, _ := gradImg.At(39, 0).RGBA()
	if r1 <= r0 {
		t.Fatalf("expected gradient to brighten left->right: left=%d right=%d", r0, r1)
	}

	// Test ProcessBatch with Mode: "edit" and transparency promotion JPG -> PNG.
	dir := t.TempDir()
	inPath := filepath.Join(dir, "in.jpg")
	f, err := os.Create(inPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = png.Encode(f, makeEditorTestImage(32, 32))
	_ = f.Close()
	// Write actual JPEG bytes so ProbeFile succeeds.
	f2, _ := os.Create(inPath)
	_ = EncodeImage(f2, makeEditorTestImage(32, 32), FormatJPG, 90)
	_ = f2.Close()

	item, err := ProbeFile(inPath)
	if err != nil {
		t.Fatalf("ProbeFile: %v", err)
	}
	item.Edits.Push(EditOp{
		ID:   "erase1",
		Kind: EditOpBrush,
		Brush: &BrushOp{
			Mode:         BrushEraseAlpha,
			Points:       []PointNorm{{X: 0.5, Y: 0.5}},
			DiameterFrac: 0.2,
			Opacity:      1.0,
		},
	})
	outDir := filepath.Join(dir, "out")
	summary, err := ProcessBatch(context.Background(), BatchSpec{
		Mode:         "edit",
		Items:        []ImageItem{item},
		TargetFormat: FormatOriginal,
		Quality:      90,
		OutDir:       outDir,
		Suffix:       "_edited",
	}, nil)
	if err != nil || summary.Succeeded != 1 {
		t.Fatalf("ProcessBatch edit failed: err=%v summary=%+v", err, summary)
	}
	if filepath.Ext(summary.Results[0].OutputPath) != ".png" {
		t.Fatalf("expected JPG with EraseAlpha to promote to .png, got %s", summary.Results[0].OutputPath)
	}
}

func TestEditorCalloutVisibilityTextSyncAndCJKWrap(t *testing.T) {
	var st EditStack
	st.Push(EditOp{
		ID:    "c1",
		Kind:  EditOpCallout,
		Label: "Callout #1",
		Callout: &CalloutOp{
			Number:     1,
			X:          0.5,
			Y:          0.5,
			RadiusFrac: 0.08,
			ColorHex:   "#D93829",
		},
	})
	st.Push(EditOp{
		ID:    "t1",
		Kind:  EditOpText,
		Label: "Text: old",
		Text: &TextOp{
			Text:         "old",
			Rect:         RectNorm{X: 0.1, Y: 0.1, W: 0.8, H: 0.3},
			ColorHex:     "#FFFFFF",
			FontSizeFrac: 0.08,
		},
	})
	st.UpdateText("t1", func(tx *TextOp) { tx.Text = "new label" })
	if st.Ops[1].Label != "Text: new label" {
		t.Fatalf("expected synced Label 'Text: new label', got %q", st.Ops[1].Label)
	}
	if !st.ToggleVisibility("c1") || !st.Ops[0].Hidden {
		t.Fatal("expected ToggleVisibility to mark c1 Hidden")
	}

	src := makeEditorTestImage(64, 64)
	out, err := ApplyEditStack(context.Background(), src, st, InpaintAISpec{})
	if err != nil {
		t.Fatalf("ApplyEditStack: %v", err)
	}
	if out.Bounds().Dx() != 64 {
		t.Fatalf("unexpected output bounds %v", out.Bounds())
	}

	// Verify CJK text wrapping does not panic or drop characters
	st.Push(EditOp{
		ID:   "t2",
		Kind: EditOpText,
		Text: &TextOp{
			Text:         "你好世界测试换行",
			Rect:         RectNorm{X: 0.1, Y: 0.5, W: 0.3, H: 0.3},
			ColorHex:     "#FFFFFF",
			FontSizeFrac: 0.15,
		},
	})
	if out2, err := ApplyEditStack(context.Background(), src, st, InpaintAISpec{}); err != nil || out2.Bounds().Dx() != 64 {
		t.Fatalf("ApplyEditStack CJK text failed: err=%v", err)
	}
}

func TestApplyEditStackAIPromptMaskAndUndo(t *testing.T) {
	dir := t.TempDir()
	src := makeTestNRGBA(32, 32, color.NRGBA{R: 20, G: 30, B: 40, A: 255})

	// Generated result is solid bright green saved on disk
	genPath := filepath.Join(dir, "prompt_result.png")
	if err := os.WriteFile(genPath, makeTestPNGBytes(t, 32, 32, color.NRGBA{R: 10, G: 220, B: 10, A: 255}), 0o600); err != nil {
		t.Fatal(err)
	}

	var st EditStack
	st.Push(EditOp{
		ID:    "ai1",
		Kind:  EditOpAIPrompt,
		Label: "AI: green center",
		AIPrompt: &AIPromptOp{
			Prompt:     "green center",
			ProfileID:  "preset:openai:gpt-image-1",
			Provider:   "openai",
			Model:      "gpt-image-1",
			FeatherPx:  2,
			ResultPath: genPath,
			Strokes: []MaskStroke{
				{
					Points:       []PointNorm{{X: 0.5, Y: 0.5}},
					DiameterFrac: 0.25,
				},
			},
		},
	})

	out, err := ApplyEditStack(context.Background(), src, st, InpaintAISpec{})
	if err != nil {
		t.Fatalf("ApplyEditStack(EditOpAIPrompt): %v", err)
	}
	// Center pixel should be edited (high green)
	if out.NRGBAAt(16, 16).G < 180 {
		t.Fatalf("expected center pixel edited, got %+v", out.NRGBAAt(16, 16))
	}
	// Corner pixel (0,0) far from center stroke must remain untouched
	if corner := out.NRGBAAt(0, 0); corner.R != 20 || corner.G != 30 || corner.B != 40 {
		t.Fatalf("expected corner pixel untouched, got %+v", corner)
	}

	// Undo restores original pixels without re-running AI
	if !st.Undo() {
		t.Fatal("expected Undo to succeed")
	}
	undone, err := ApplyEditStack(context.Background(), src, st, InpaintAISpec{})
	if err != nil {
		t.Fatalf("ApplyEditStack after undo: %v", err)
	}
	if center := undone.NRGBAAt(16, 16); center.R != 20 || center.G != 30 || center.B != 40 {
		t.Fatalf("expected center pixel restored after undo, got %+v", center)
	}

	// Missing cached result returns ErrMissingAIResult
	_ = st.Redo()
	_ = os.Remove(genPath)
	if _, err := ApplyEditStack(context.Background(), src, st, InpaintAISpec{}); !errors.Is(err, ErrMissingAIResult) {
		t.Fatalf("expected ErrMissingAIResult when file deleted, got %v", err)
	}
}
