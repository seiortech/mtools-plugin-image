package imgui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) handleEditToolEventLocked(event pluginapi.UIEvent, it *imgproc.ImageItem, session *pluginapi.UISession) (handled bool, shouldRender bool, previewDelay time.Duration) {
	previewDelay = -1
	switch event.Node {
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
			u.persistPluginSettingLocked("inpaint_model_path", u.customInpaintModelPath, session)
			u.refreshInpaintAIStatusLocked()
			return true, true, 15 * time.Millisecond
		}
		return true, false, -1
	case "btn.inpaint_locate_runtime":
		if event.Value != "" {
			u.customRTPath = strings.TrimSpace(event.Value)
			u.persistPluginSettingLocked("onnx_runtime_path", u.customRTPath, session)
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

	}
	return false, false, -1
}
