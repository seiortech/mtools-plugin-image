package imgui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const paletteAssetName = "palette_swatches.png"

var editPaletteHexes = [14]string{
	"#1F2822", "#FFFFFF", "#D93829", "#E67E22", "#F1C40F", "#2F5D3A", "#4A5D45",
	"#1432B4", "#0EA5E9", "#7C3AED", "#DB2777", "#6B8064", "#DCE6D5", "#64748B",
}

func (u *LiveUI) initEditDefaults() {
	u.editTool = "eraser"
	u.editBrushMode = imgproc.BrushPaint
	u.editCalloutNext = 1
	u.editColorHex = "#D93829"
	u.editColor2Hex = "#4A5D45"
	u.editGradAngle = 45
	u.editBrushSize = 24
	u.editOpacity = 100
	u.editInpaintEngine = imgproc.InpaintEngineTelea
	u.editAutoFillLoops = true
	u.editFillMode = "bucket"
	u.editFillTolerance = 24
	u.editRedactMode = imgproc.RedactPixelate
	u.editRedactRegion = "box"
	u.editRedactStrength = 16
	u.editShapeKind = imgproc.ShapeArrow
	u.editShapeStroke = 4
	u.editTextFont = imgproc.FontBold
	u.editTextSize = 28
	u.editTextDraft = "Label"
	u.editTextBoxHex = "#1F2822"
	u.editTextOutline = true
	u.inpaintPreset = imgproc.InpaintPresetLaMa
}

func (u *LiveUI) refreshInpaintAIStatusLocked() {
	mPath, rtPath := imgproc.ResolveInpaintModelComponentsIn(u.sharedToolsDir, u.dataDir, u.customInpaintModelPath, u.customRTPath)
	u.inpaintModelFound = mPath != ""
	u.inpaintRuntimeFound = rtPath != ""
	u.inpaintModelReady = u.inpaintModelFound && u.inpaintRuntimeFound
}

func (u *LiveUI) ensurePaletteAssetLocked(session *pluginapi.UISession) {
	if u.paletteAsset != "" || session == nil || session.AssetsDir() == "" {
		return
	}
	const (
		cols   = 7
		rows   = 2
		cellW  = 40
		cellH  = 32
		imgW   = cols * cellW
		imgH   = rows * cellH
	)
	img := image.NewNRGBA(image.Rect(0, 0, imgW, imgH))
	border := color.NRGBA{R: 31, G: 40, B: 34, A: 255}
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			idx := r*cols + c
			col, err := imgproc.ParseHexColor(editPaletteHexes[idx])
			if err != nil {
				col = color.RGBA{R: 31, G: 40, B: 34, A: 255}
			}
			x0, y0 := c*cellW, r*cellH
			for y := y0; y < y0+cellH; y++ {
				rowOff := y * img.Stride
				for x := x0; x < x0+cellW; x++ {
					o := rowOff + x*4
					if x == x0 || x == x0+cellW-1 || y == y0 || y == y0+cellH-1 {
						img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = border.R, border.G, border.B, border.A
					} else {
						img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = col.R, col.G, col.B, 255
					}
				}
			}
		}
	}
	if data, err := encodeFastPNG(img); err == nil {
		if writeAssetAtomic(session.AssetsDir(), paletteAssetName, data) == nil {
			u.paletteAsset = paletteAssetName
		}
	}
}

func (u *LiveUI) nextEditOpIDLocked() string {
	u.editOpSeq++
	return fmt.Sprintf("op_%d", u.editOpSeq)
}

func (u *LiveUI) currentItemLocked() *imgproc.ImageItem {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		return nil
	}
	return &u.items[u.selectedIdx]
}

func parseCanvasPoints(val string, canvasW, canvasH float64) []imgproc.PointNorm {
	if canvasW <= 0 || canvasH <= 0 || strings.TrimSpace(val) == "" {
		return nil
	}
	parts := strings.Split(val, ";")
	pts := make([]imgproc.PointNorm, 0, len(parts))
	for _, p := range parts {
		xy := strings.Split(strings.TrimSpace(p), ",")
		if len(xy) != 2 {
			continue
		}
		x, err1 := strconv.ParseFloat(strings.TrimSpace(xy[0]), 64)
		y, err2 := strconv.ParseFloat(strings.TrimSpace(xy[1]), 64)
		if err1 != nil || err2 != nil {
			continue
		}
		pts = append(pts, imgproc.PointNorm{
			X: clampFloat(x/canvasW, 0, 1),
			Y: clampFloat(y/canvasH, 0, 1),
		})
	}
	return pts
}

func (u *LiveUI) activeEditCanvasDimsLocked() (float64, float64) {
	if u.afterW > 0 && u.afterH > 0 {
		return u.afterW, u.afterH
	}
	return max(u.beforeW, 120), max(u.beforeH, 120)
}

func (u *LiveUI) sampleCachedColorAtLocked(pt imgproc.PointNorm) (string, bool) {
	it := u.currentItemLocked()
	if it == nil {
		return "", false
	}
	img, ok := u.previewLRU.Get(it.Path)
	if !ok || img == nil {
		return "", false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return "", false
	}
	px := clampInt(int(math.Round(pt.X*float64(w-1))), 0, w-1)
	py := clampInt(int(math.Round(pt.Y*float64(h-1))), 0, h-1)
	r, g, bl, _ := img.At(b.Min.X+px, b.Min.Y+py).RGBA()
	return fmt.Sprintf("#%02X%02X%02X", uint8(r>>8), uint8(g>>8), uint8(bl>>8)), true
}

func (u *LiveUI) commitPendingInpaintLocked(session *pluginapi.UISession) (bool, time.Duration) {
	it := u.currentItemLocked()
	if it == nil || len(u.pendingMaskStrokes) == 0 {
		return false, -1
	}
	strokes := make([]imgproc.MaskStroke, len(u.pendingMaskStrokes))
	for i, st := range u.pendingMaskStrokes {
		cp := st
		cp.Points = append([]imgproc.PointNorm(nil), st.Points...)
		strokes[i] = cp
	}
	it.Edits.Push(imgproc.EditOp{
		ID:    u.nextEditOpIDLocked(),
		Kind:  imgproc.EditOpInpaint,
		Label: fmt.Sprintf("%s (%s)", u.t("edit.tool_eraser"), string(u.editInpaintEngine)),
		Inpaint: &imgproc.InpaintOp{
			Engine:        u.editInpaintEngine,
			Strokes:       strokes,
			AutoFillLoops: u.editAutoFillLoops,
			DilatePx:      2,
		},
	})
	u.pendingMaskStrokes = nil
	if session != nil {
		session.Logger().Info("object removal queued",
			"component", "edit",
			"engine", string(u.editInpaintEngine),
			"strokes", len(strokes),
		)
	}
	return true, 0
}

func (u *LiveUI) handleEditEventLocked(event pluginapi.UIEvent, session *pluginapi.UISession) (handled bool, shouldRender bool, previewDelay time.Duration) {
	previewDelay = -1
	it := u.currentItemLocked()

	if u.running {
		switch event.Node {
		case "btn.edit_compare", "btn.edit_peek_orig":
			// Allow view-only toggles while batch job is running.
		default:
			if strings.HasPrefix(event.Node, "edit.") || strings.HasPrefix(event.Node, "btn.edit_") ||
				strings.HasPrefix(event.Node, "chk.edit_") || strings.HasPrefix(event.Node, "slider.edit_") ||
				strings.HasPrefix(event.Node, "btn.inpaint_") || strings.HasPrefix(event.Node, "btn.prompt_") ||
				strings.HasPrefix(event.Node, "slider.prompt_") || strings.HasPrefix(event.Node, "prompt.") ||
				strings.HasPrefix(event.Node, "profiles.") || strings.HasPrefix(event.Node, "btn.profiles_") ||
				strings.HasPrefix(event.Node, "chk.profiles_") {
				return true, false, -1
			}
		}
	}

	if strings.HasPrefix(event.Node, "edit.tool.") {
		tool := strings.TrimPrefix(event.Node, "edit.tool.")
		switch tool {
		case "eraser", "ai_prompt", "brush", "fill", "text", "callout", "redact", "shape", "clone", "adjust", "watermark":
			u.editTool = tool
			u.editEyedropper = false
			u.editClonePicking = false
			if tool == "eraser" {
				u.refreshInpaintAIStatusLocked()
			} else if tool == "ai_prompt" {
				u.refreshLocalPromptStatusLocked()
			}
			return true, true, -1
		}
		return true, false, -1
	}

	if strings.HasPrefix(event.Node, "btn.edit_vis.") {
		id := strings.TrimPrefix(event.Node, "btn.edit_vis.")
		if it != nil && it.Edits.ToggleVisibility(id) {
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	}

	if strings.HasPrefix(event.Node, "btn.edit_swatch.") {
		hex := strings.TrimPrefix(event.Node, "btn.edit_swatch.")
		if !strings.HasPrefix(hex, "#") {
			hex = "#" + hex
		}
		if col, err := imgproc.ParseHexColor(hex); err == nil {
			u.editColorHex = imgproc.FormatHexColor(col)
			u.editColorInput = ""
			u.editColorErr = ""
			return true, true, -1
		}
		return true, false, -1
	}

	if strings.HasPrefix(event.Node, "edit.hist.rm.") {
		id := strings.TrimPrefix(event.Node, "edit.hist.rm.")
		if it != nil && it.Edits.RemoveByID(id) {
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	}

	if strings.HasPrefix(event.Node, "edit.text.") {
		id := strings.TrimPrefix(event.Node, "edit.text.")
		if it == nil {
			return true, false, -1
		}
		u.editTextSelectedID = id
		for _, op := range it.Edits.Ops {
			if op.ID == id && op.Text != nil {
				u.editTextDraft = op.Text.Text
				u.editTextFont = op.Text.FontStyle
				if op.Text.FontSizeFrac > 0 {
					u.editTextSize = clampInt(int(math.Round(op.Text.FontSizeFrac*500.0)), 12, 120)
				}
				u.editTextHasBox = op.Text.BgColorHex != ""
				u.editTextOutline = op.Text.OutlineColorHex != ""
				break
			}
		}
		if event.Kind == pluginapi.UIEventDragEnd || event.Kind == pluginapi.UIEventResize {
			cw, ch := u.activeEditCanvasDimsLocked()
			parts := strings.Split(event.Value, ",")
			if len(parts) >= 2 && cw > 0 && ch > 0 {
				x, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
				y, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
				if err1 == nil && err2 == nil {
					it.Edits.UpdateText(id, func(tx *imgproc.TextOp) {
						tx.Rect.X = clampFloat(x/cw, 0, 0.95)
						tx.Rect.Y = clampFloat(y/ch, 0, 0.95)
						if len(parts) >= 4 {
							w, err3 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
							h, err4 := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
							if err3 == nil && err4 == nil {
								tx.Rect.W = clampFloat(w/cw, 0.08, 1.0)
								tx.Rect.H = clampFloat(h/ch, 0.05, 1.0)
							}
						}
						tx.Rect = tx.Rect.Clamp()
					})
					return true, true, 15 * time.Millisecond
				}
			}
		}
		return true, true, -1
	}

	switch event.Node {
	case "btn.edit_undo":
		if it != nil && it.Edits.Undo() {
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "btn.edit_redo":
		if it != nil && it.Edits.Redo() {
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "btn.edit_reset":
		u.pendingMaskStrokes = nil
		if it != nil {
			it.Edits = imgproc.EditStack{}
			return true, true, 0
		}
		return true, false, -1
	case "btn.edit_compare":
		u.editCompare = !u.editCompare
		u.recalcPreviewDisplayBoundsLocked()
		return true, true, -1
	case "btn.edit_peek_orig":
		u.editHoldOriginal = !u.editHoldOriginal
		return true, true, -1

	case "edit.palette.canvas":
		if event.Kind == pluginapi.UIEventClick {
			xy := strings.Split(strings.TrimSpace(event.Value), ",")
			if len(xy) == 2 {
				x, err1 := strconv.ParseFloat(xy[0], 64)
				y, err2 := strconv.ParseFloat(xy[1], 64)
				if err1 == nil && err2 == nil {
					colIdx := clampInt(int(x/40.0), 0, 6)
					rowIdx := clampInt(int(y/32.0), 0, 1)
					u.editColorHex = editPaletteHexes[rowIdx*7+colIdx]
					u.editColorInput = ""
					u.editColorErr = ""
					return true, true, -1
				}
			}
		}
		return true, false, -1

	case "edit.color_hex":
		raw := strings.TrimSpace(event.Value)
		u.editColorInput = raw
		if raw == "" {
			u.editColorErr = ""
			return true, false, -1
		}
		if col, err := imgproc.ParseHexColor(raw); err == nil {
			u.editColorHex = imgproc.FormatHexColor(col)
			u.editColorErr = ""
			return true, true, -1
		}
		u.editColorErr = u.t("edit.invalid_hex")
		return true, true, -1

	case "btn.edit_eyedropper":
		u.editEyedropper = !u.editEyedropper
		u.editClonePicking = false
		return true, true, -1

	case "slider.edit_brush_size":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.editBrushSize = clampInt(int(math.Round(v)), 4, 120)
			return true, true, -1
		}
		return true, false, -1

	case "slider.edit_opacity":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.editOpacity = clampInt(int(math.Round(v)), 10, 100)
			return true, true, -1
		}
		return true, false, -1

	// Object Eraser controls
	case "edit.inpaint_engine":
		switch event.Value {
		case string(imgproc.InpaintEngineTelea):
			u.editInpaintEngine = imgproc.InpaintEngineTelea
		case string(imgproc.InpaintEnginePatchMatch):
			u.editInpaintEngine = imgproc.InpaintEnginePatchMatch
		case string(imgproc.InpaintEngineAI):
			u.editInpaintEngine = imgproc.InpaintEngineAI
			u.refreshInpaintAIStatusLocked()
		}
		return true, true, -1
	case "chk.edit_autofill":
		u.editAutoFillLoops = !u.editAutoFillLoops
		return true, true, -1
	case "chk.edit_autoerase":
		u.editAutoErase = !u.editAutoErase
		return true, true, -1
	case "chk.edit_mask_eraser":
		u.editMaskEraser = !u.editMaskEraser
		return true, true, -1
	case "btn.edit_mask_clear":
		u.pendingMaskStrokes = nil
		return true, true, -1
	case "btn.edit_erase_apply":
		ok, delay := u.commitPendingInpaintLocked(session)
		return true, ok, delay

	case "btn.inpaint_dl_lama":
		if !u.downloadingInpaint {
			u.startInpaintDownloadLocked(imgproc.InpaintPresetLaMa, session)
			return true, true, -1
		}
		return true, false, -1
	case "btn.inpaint_dl_migan":
		if !u.downloadingInpaint {
			u.startInpaintDownloadLocked(imgproc.InpaintPresetMIGAN, session)
			return true, true, -1
		}
		return true, false, -1
	case "btn.inpaint_locate":
		if event.Value != "" {
			u.customInpaintModelPath = strings.TrimSpace(event.Value)
			u.refreshInpaintAIStatusLocked()
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "btn.inpaint_locate_runtime":
		if event.Value != "" {
			u.customRTPath = strings.TrimSpace(event.Value)
			u.refreshAIStatusLocked()
			u.refreshInpaintAIStatusLocked()
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1

	// Brush controls
	case "edit.brush_mode":
		switch event.Value {
		case string(imgproc.BrushPaint), string(imgproc.BrushHighlighter), string(imgproc.BrushEraseAlpha), string(imgproc.BrushEraseRestore):
			u.editBrushMode = imgproc.BrushMode(event.Value)
			return true, true, -1
		}
		return true, false, -1

	// Fill & Background controls
	case "edit.fill_mode":
		switch event.Value {
		case "bucket", "solid", "gradient", "image":
			u.editFillMode = event.Value
			return true, true, -1
		}
		return true, false, -1
	case "chk.edit_fill_erase":
		u.editFillErase = !u.editFillErase
		return true, true, -1
	case "slider.edit_fill_tol":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.editFillTolerance = clampInt(int(math.Round(v)), 1, 100)
			return true, true, -1
		}
		return true, false, -1
	case "edit.color2_hex":
		raw := strings.TrimSpace(event.Value)
		if raw == "" {
			u.editColorErr = ""
			return true, false, -1
		}
		if col, err := imgproc.ParseHexColor(raw); err == nil {
			u.editColor2Hex = imgproc.FormatHexColor(col)
			u.editColorErr = ""
			return true, true, -1
		}
		u.editColorErr = u.t("edit.invalid_hex")
		return true, true, -1
	case "edit.grad_angle":
		if deg, err := strconv.Atoi(strings.TrimSpace(event.Value)); err == nil {
			u.editGradAngle = deg
			return true, true, -1
		}
		return true, false, -1
	case "edit.bg_image_pick":
		if event.Value != "" {
			u.editBgImagePath = strings.TrimSpace(event.Value)
			return true, true, -1
		}
		return true, false, -1
	case "slider.edit_bg_blur":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.editBgBlur = clampInt(int(math.Round(v)), 0, 30)
			return true, true, -1
		}
		return true, false, -1
	case "btn.edit_fill_apply":
		if it != nil {
			spec := imgproc.BGRemoveSpec{
				Mode:        imgproc.BGRemoveCornerFlood,
				Tolerance:   u.editFillTolerance,
				Feather:     2,
				BgFill:      u.editFillMode,
				BgColorHex:  u.editColorHex,
				BgGradHex2:  u.editColor2Hex,
				BgGradAngle: u.editGradAngle,
				BgImagePath: u.editBgImagePath,
				BgImageBlur: float64(u.editBgBlur),
			}
			it.Edits.Push(imgproc.EditOp{
				ID:    u.nextEditOpIDLocked(),
				Kind:  imgproc.EditOpFillBG,
				Label: fmt.Sprintf("%s (%s)", u.t("edit.tool_fill"), u.editFillMode),
				FillBG: &imgproc.FillBGOp{
					Spec:        spec,
					RemoveFirst: true,
				},
			})
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1

	// Redact controls
	case "edit.redact_mode":
		if event.Value == string(imgproc.RedactPixelate) || event.Value == string(imgproc.RedactBlur) {
			u.editRedactMode = imgproc.RedactMode(event.Value)
			return true, true, -1
		}
		return true, false, -1
	case "edit.redact_region":
		if event.Value == "box" || event.Value == "brush" {
			u.editRedactRegion = event.Value
			return true, true, -1
		}
		return true, false, -1
	case "slider.edit_redact_strength":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.editRedactStrength = clampInt(int(math.Round(v)), 4, 40)
			return true, true, -1
		}
		return true, false, -1

	// Shapes controls
	case "edit.shape_kind":
		switch event.Value {
		case string(imgproc.ShapeArrow), string(imgproc.ShapeRect), string(imgproc.ShapeEllipse), string(imgproc.ShapeLine):
			u.editShapeKind = imgproc.ShapeKind(event.Value)
			return true, true, -1
		}
		return true, false, -1
	case "slider.edit_shape_stroke":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.editShapeStroke = clampInt(int(math.Round(v)), 2, 24)
			return true, true, -1
		}
		return true, false, -1
	case "chk.edit_shape_filled":
		u.editShapeFilled = !u.editShapeFilled
		return true, true, -1

	// Clone Stamp controls
	case "btn.edit_clone_pick":
		u.editClonePicking = true
		return true, true, -1

	// Text controls
	case "edit.text_draft":
		u.editTextDraft = event.Value
		if it != nil && u.editTextSelectedID != "" {
			if it.Edits.UpdateText(u.editTextSelectedID, func(tx *imgproc.TextOp) { tx.Text = event.Value }) {
				return true, true, 120 * time.Millisecond
			}
		}
		return true, true, -1
	case "edit.text_font":
		switch event.Value {
		case string(imgproc.FontSans), string(imgproc.FontBold), string(imgproc.FontItalic), string(imgproc.FontMono):
			u.editTextFont = imgproc.FontStyle(event.Value)
			if it != nil && u.editTextSelectedID != "" {
				if it.Edits.UpdateText(u.editTextSelectedID, func(tx *imgproc.TextOp) { tx.FontStyle = u.editTextFont }) {
					return true, true, 15 * time.Millisecond
				}
			}
			return true, true, -1
		}
		return true, false, -1
	case "slider.edit_text_size":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.editTextSize = clampInt(int(math.Round(v)), 12, 120)
			if it != nil && u.editTextSelectedID != "" {
				frac := float64(u.editTextSize) / 500.0
				if it.Edits.UpdateText(u.editTextSelectedID, func(tx *imgproc.TextOp) { tx.FontSizeFrac = frac }) {
					return true, true, 120 * time.Millisecond
				}
			}
			return true, true, -1
		}
		return true, false, -1
	case "chk.edit_text_box":
		u.editTextHasBox = !u.editTextHasBox
		if it != nil && u.editTextSelectedID != "" {
			bgHex := ""
			if u.editTextHasBox {
				bgHex = u.editTextBoxHex
			}
			if it.Edits.UpdateText(u.editTextSelectedID, func(tx *imgproc.TextOp) { tx.BgColorHex = bgHex }) {
				return true, true, 15 * time.Millisecond
			}
		}
		return true, true, -1
	case "chk.edit_text_outline":
		u.editTextOutline = !u.editTextOutline
		if it != nil && u.editTextSelectedID != "" {
			outHex := ""
			if u.editTextOutline {
				outHex = "#1F2822"
			}
			if it.Edits.UpdateText(u.editTextSelectedID, func(tx *imgproc.TextOp) { tx.OutlineColorHex = outHex }) {
				return true, true, 15 * time.Millisecond
			}
		}
		return true, true, -1
	case "btn.edit_text_add":
		if it != nil && strings.TrimSpace(u.editTextDraft) != "" {
			id := u.nextEditOpIDLocked()
			bgHex := ""
			if u.editTextHasBox {
				bgHex = u.editTextBoxHex
			}
			outHex := ""
			if u.editTextOutline {
				outHex = "#1F2822"
			}
			it.Edits.Push(imgproc.EditOp{
				ID:    id,
				Kind:  imgproc.EditOpText,
				Label: fmt.Sprintf("%s: %s", u.t("edit.tool_text"), safeUIText(u.editTextDraft, 16)),
				Text: &imgproc.TextOp{
					Text:            u.editTextDraft,
					Rect:            imgproc.RectNorm{X: 0.15, Y: 0.42, W: 0.7, H: 0.16},
					ColorHex:        u.editColorHex,
					BgColorHex:      bgHex,
					OutlineColorHex: outHex,
					FontStyle:       u.editTextFont,
					FontSizeFrac:    float64(u.editTextSize) / 500.0,
					Opacity:         float64(u.editOpacity) / 100.0,
				},
			})
			u.editTextSelectedID = id
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1

	// Adjustments controls
	case "edit.adjust_preset":
		if it != nil {
			val := event.Value
			if val == "none" {
				val = ""
			}
			it.Edits.Adjust.Preset = val
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "slider.edit_brightness":
		if it != nil {
			if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
				it.Edits.Adjust.Brightness = clampFloat(v, -100, 100)
				return true, true, 120 * time.Millisecond
			}
		}
		return true, false, -1
	case "slider.edit_contrast":
		if it != nil {
			if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
				it.Edits.Adjust.Contrast = clampFloat(v, -100, 100)
				return true, true, 120 * time.Millisecond
			}
		}
		return true, false, -1
	case "slider.edit_saturation":
		if it != nil {
			if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
				it.Edits.Adjust.Saturation = clampFloat(v, -100, 100)
				return true, true, 120 * time.Millisecond
			}
		}
		return true, false, -1
	case "slider.edit_exposure":
		if it != nil {
			if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
				it.Edits.Adjust.Exposure = clampFloat(v, -100, 100)
				return true, true, 120 * time.Millisecond
			}
		}
		return true, false, -1
	case "slider.edit_sharpen":
		if it != nil {
			if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
				it.Edits.Adjust.Sharpen = clampFloat(v, 0, 100)
				return true, true, 120 * time.Millisecond
			}
		}
		return true, false, -1
	case "btn.edit_adjust_reset":
		if it != nil {
			it.Edits.Adjust = imgproc.AdjustmentsSpec{}
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "btn.edit_apply_adjust_all":
		if it != nil {
			adj := it.Edits.Adjust
			for i := range u.items {
				u.items[i].Edits.Adjust = adj
			}
			u.statusMsg = u.t("edit.applied_all")
			return true, true, -1
		}
		return true, false, -1

	// Watermark controls
	case "chk.edit_wm_enabled":
		if it != nil {
			it.Edits.Watermark.Enabled = !it.Edits.Watermark.Enabled
			if it.Edits.Watermark.Enabled && it.Edits.Watermark.Kind == "" {
				it.Edits.Watermark.Kind = "text"
				if it.Edits.Watermark.Text == "" {
					it.Edits.Watermark.Text = "mtools"
				}
				if it.Edits.Watermark.Placement == "" {
					it.Edits.Watermark.Placement = "br"
				}
				if it.Edits.Watermark.Scale <= 0 {
					it.Edits.Watermark.Scale = 0.14
				}
				if it.Edits.Watermark.Opacity <= 0 {
					it.Edits.Watermark.Opacity = 0.45
				}
				if it.Edits.Watermark.ColorHex == "" {
					it.Edits.Watermark.ColorHex = "#FFFFFF"
				}
			}
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "edit.wm_kind":
		if it != nil && (event.Value == "text" || event.Value == "logo") {
			it.Edits.Watermark.Kind = event.Value
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "edit.wm_text":
		if it != nil {
			it.Edits.Watermark.Text = event.Value
			return true, true, 120 * time.Millisecond
		}
		return true, false, -1
	case "edit.wm_logo_pick":
		if it != nil && event.Value != "" {
			it.Edits.Watermark.LogoPath = strings.TrimSpace(event.Value)
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "edit.wm_placement":
		if it != nil {
			it.Edits.Watermark.Placement = event.Value
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "slider.edit_wm_opacity":
		if it != nil {
			if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
				it.Edits.Watermark.Opacity = clampFloat(v/100.0, 0.05, 1.0)
				return true, true, 120 * time.Millisecond
			}
		}
		return true, false, -1
	case "slider.edit_wm_scale":
		if it != nil {
			if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
				it.Edits.Watermark.Scale = clampFloat(v/100.0, 0.05, 0.5)
				return true, true, 120 * time.Millisecond
			}
		}
		return true, false, -1
	case "btn.edit_apply_wm_all":
		if it != nil {
			wm := it.Edits.Watermark
			for i := range u.items {
				u.items[i].Edits.Watermark = wm
			}
			u.statusMsg = u.t("edit.applied_all")
			return true, true, -1
		}
		return true, false, -1

	// Interactive canvas click / stroke
	case "edit.canvas":
		if it == nil {
			return true, false, -1
		}
		cw, ch := u.activeEditCanvasDimsLocked()
		if event.Kind == pluginapi.UIEventClick {
			pts := parseCanvasPoints(event.Value, cw, ch)
			if len(pts) == 0 {
				return true, false, -1
			}
			pt := pts[0]
			if u.editEyedropper {
				if hex, ok := u.sampleCachedColorAtLocked(pt); ok {
					u.editColorHex = hex
					u.editColorInput = ""
					u.editColorErr = ""
				}
				u.editEyedropper = false
				return true, true, -1
			}
			if u.editTool == "callout" {
				num := u.editCalloutNext
				if num <= 0 {
					num = 1
				}
				u.editCalloutNext = num + 1
				it.Edits.Push(imgproc.EditOp{
					ID:    u.nextEditOpIDLocked(),
					Kind:  imgproc.EditOpCallout,
					Label: fmt.Sprintf("%s #%d", u.t("edit.tool_callout"), num),
					Callout: &imgproc.CalloutOp{
						Number:     num,
						X:          pt.X,
						Y:          pt.Y,
						RadiusFrac: 0.028,
						ColorHex:   u.editColorHex,
					},
				})
				return true, true, 15 * time.Millisecond
			}
			if u.editTool == "clone" && (u.editClonePicking || u.editCloneSrc == nil) {
				u.editCloneSrc = &pt
				u.editClonePicking = false
				return true, true, -1
			}
			if u.editTool == "fill" && u.editFillMode == "bucket" {
				if _, err := imgproc.ParseHexColor(u.editColorHex); err != nil {
					u.editColorErr = u.t("edit.invalid_hex")
					return true, true, -1
				}
				it.Edits.Push(imgproc.EditOp{
					ID:    u.nextEditOpIDLocked(),
					Kind:  imgproc.EditOpFloodFill,
					Label: u.t("edit.bucket_fill"),
					FloodFill: &imgproc.FloodFillOp{
						Origin:    pt,
						ColorHex:  u.editColorHex,
						Tolerance: u.editFillTolerance,
						Erase:     u.editFillErase,
					},
				})
				return true, true, 15 * time.Millisecond
			}
			return true, false, -1
		}

		if event.Kind == pluginapi.UIEventStroke {
			pts := parseCanvasPoints(event.Value, cw, ch)
			if len(pts) == 0 {
				return true, false, -1
			}
			minDim := max(min(cw, ch), 1.0)
			zoom := max(u.previewZoom, 0.25)
			diamFrac := clampFloat((float64(u.editBrushSize)/zoom)/minDim, 0.004, 0.35)
			opacity := float64(u.editOpacity) / 100.0

			switch u.editTool {
			case "eraser":
				if len(u.pendingMaskStrokes) >= 256 {
					return true, false, -1
				}
				u.pendingMaskStrokes = append(u.pendingMaskStrokes, imgproc.MaskStroke{
					Points:       pts,
					DiameterFrac: diamFrac,
					Eraser:       u.editMaskEraser,
				})
				if u.editAutoErase && !u.editMaskEraser {
					ok, delay := u.commitPendingInpaintLocked(session)
					return true, ok, delay
				}
				return true, true, -1

			case "ai_prompt":
				if !u.promptMaskMode || len(u.pendingPromptMaskStrokes) >= 256 {
					return true, false, -1
				}
				u.pendingPromptMaskStrokes = append(u.pendingPromptMaskStrokes, imgproc.MaskStroke{
					Points:       pts,
					DiameterFrac: diamFrac,
					Eraser:       u.editMaskEraser,
				})
				return true, true, -1

			case "brush":
				mode := u.editBrushMode
				if mode == "" {
					mode = imgproc.BrushPaint
				}
				it.Edits.Push(imgproc.EditOp{
					ID:    u.nextEditOpIDLocked(),
					Kind:  imgproc.EditOpBrush,
					Label: fmt.Sprintf("%s (%s)", u.t("edit.tool_brush"), string(mode)),
					Brush: &imgproc.BrushOp{
						Mode:         mode,
						Points:       pts,
						DiameterFrac: diamFrac,
						ColorHex:     u.editColorHex,
						Opacity:      opacity,
					},
				})
				return true, true, 15 * time.Millisecond

			case "clone":
				if u.editClonePicking || u.editCloneSrc == nil {
					srcPt := pts[0]
					u.editCloneSrc = &srcPt
					u.editClonePicking = false
					return true, true, -1
				}
				it.Edits.Push(imgproc.EditOp{
					ID:    u.nextEditOpIDLocked(),
					Kind:  imgproc.EditOpClone,
					Label: u.t("edit.tool_clone"),
					Clone: &imgproc.CloneOp{
						Src:          *u.editCloneSrc,
						Points:       pts,
						DiameterFrac: diamFrac,
						Opacity:      opacity,
					},
				})
				return true, true, 15 * time.Millisecond

			case "redact":
				op := imgproc.RedactOp{
					Mode:     u.editRedactMode,
					Strength: u.editRedactStrength,
				}
				if u.editRedactRegion == "brush" {
					op.Strokes = []imgproc.MaskStroke{{Points: pts, DiameterFrac: diamFrac}}
				} else {
					if len(pts) < 2 {
						return true, false, -1
					}
					p0, p1 := pts[0], pts[len(pts)-1]
					rc := imgproc.RectNorm{
						X: min(p0.X, p1.X),
						Y: min(p0.Y, p1.Y),
						W: math.Abs(p1.X - p0.X),
						H: math.Abs(p1.Y - p0.Y),
					}.Clamp()
					if rc.W < 0.005 || rc.H < 0.005 {
						return true, false, -1
					}
					op.Rect = &rc
				}
				it.Edits.Push(imgproc.EditOp{
					ID:     u.nextEditOpIDLocked(),
					Kind:   imgproc.EditOpRedact,
					Label:  fmt.Sprintf("%s (%s)", u.t("edit.tool_redact"), string(u.editRedactMode)),
					Redact: &op,
				})
				return true, true, 15 * time.Millisecond

			case "shape":
				if len(pts) < 2 {
					return true, false, -1
				}
				p0, p1 := pts[0], pts[len(pts)-1]
				if math.Hypot(p1.X-p0.X, p1.Y-p0.Y) < 0.005 {
					return true, false, -1
				}
				it.Edits.Push(imgproc.EditOp{
					ID:    u.nextEditOpIDLocked(),
					Kind:  imgproc.EditOpShape,
					Label: fmt.Sprintf("%s (%s)", u.t("edit.tool_shape"), string(u.editShapeKind)),
					Shape: &imgproc.ShapeOp{
						Kind:       u.editShapeKind,
						Start:      p0,
						End:        p1,
						ColorHex:   u.editColorHex,
						StrokeFrac: clampFloat((float64(u.editShapeStroke)/zoom)/minDim, 0.002, 0.06),
						Filled:     u.editShapeFilled,
						Opacity:    opacity,
					},
				})
				return true, true, 15 * time.Millisecond
			}
		}
		return true, false, -1
	}

	if handled, r, d := u.handlePromptEventLocked(event, session); handled {
		return true, r, d
	}

	return false, false, -1
}

func (u *LiveUI) startInpaintDownloadLocked(preset imgproc.InpaintModelPreset, session *pluginapi.UISession) {
	dlCtx, dlCancel := context.WithCancel(u.sessionCtx)
	u.downloadingInpaint = true
	u.inpaintDownloadCancel = dlCancel
	u.inpaintPreset = preset
	u.progressDone = 0
	u.progressTotal = 100
	u.progressMsg = u.t("inpaint.downloading")
	u.wg.Add(1)
	go u.runDownloadInpaintModel(dlCtx, preset, session)
}

func (u *LiveUI) runDownloadInpaintModel(ctx context.Context, preset imgproc.InpaintModelPreset, session *pluginapi.UISession) {
	defer u.wg.Done()
	u.mu.Lock()
	sharedDir := u.sharedToolsDir
	if sharedDir == "" && session != nil {
		sharedDir = session.SharedToolsDir()
	}
	dataDir := u.dataDir
	customModel := u.customInpaintModelPath
	customRT := u.customRTPath
	u.mu.Unlock()

	if session != nil {
		session.Logger().Info("inpaint model download started", "component", "inpaint", "preset", string(preset))
	}

	modelPath, rtPath, err := imgproc.FetchInpaintModelAndRuntimePaths(
		ctx,
		sharedDir,
		dataDir,
		customModel,
		customRT,
		preset,
		imgproc.ModelFetcherConfig{},
		func(done, total float64, stage string) {
			u.mu.Lock()
			u.progressDone = int(done)
			u.progressTotal = max(int(total), 1)
			u.progressMsg = stage
			u.mu.Unlock()
			u.renderThrottled(session, false)
		},
	)

	u.mu.Lock()
	u.downloadingInpaint = false
	u.inpaintDownloadCancel = nil
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			if errors.Is(err, imgproc.ErrInvalidAIModel) {
				u.errorMsg = u.t("inpaint.err_invalid_model")
			} else {
				u.errorMsg = u.formatAIDownloadError(err)
			}
			if session != nil {
				session.Logger().Error("inpaint model download failed", "component", "inpaint", "preset", string(preset), "err", pluginapi.RedactString(err.Error()))
			}
		} else if session != nil {
			session.Logger().Info("inpaint model download canceled", "component", "inpaint")
		}
		u.progressMsg = ""
	} else {
		u.customInpaintModelPath = modelPath
		if rtPath != "" {
			u.customRTPath = rtPath
		}
		u.refreshAIStatusLocked()
		u.refreshInpaintAIStatusLocked()
		u.statusMsg = u.t("inpaint.ai_ready")
		u.progressMsg = ""
		if session != nil {
			session.Logger().Info("inpaint model ready", "component", "inpaint", "preset", string(preset))
		}
		if len(u.items) > 0 {
			u.schedulePreviewLocked(0, session)
		}
	}
	u.mu.Unlock()
	u.renderThrottled(session, true)
}
