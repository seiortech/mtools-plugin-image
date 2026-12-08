package imgui

import (
	"fmt"
	"math"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildEditStageLocked() pluginapi.UINode {
	it := u.items[u.selectedIdx]

	toolBtns := []struct {
		id    string
		icon  string
		label string
	}{
		{"eraser", "eraser", u.t("edit.tool_eraser")},
		{"ai_prompt", "wand", u.t("edit.tool_ai_prompt")},
		{"brush", "brush", u.t("edit.tool_brush")},
		{"fill", "bucket", u.t("edit.tool_fill")},
		{"text", "type", u.t("edit.tool_text")},
		{"callout", "plus", u.t("edit.tool_callout")},
		{"redact", "redact", u.t("edit.tool_redact")},
		{"shape", "shapes", u.t("edit.tool_shape")},
		{"clone", "stamp", u.t("edit.tool_clone")},
		{"adjust", "sliders", u.t("edit.tool_adjust")},
		{"watermark", "layers", u.t("edit.tool_watermark")},
	}

	var stripLeft []pluginapi.UINode
	for _, tb := range toolBtns {
		v := "ghost"
		sel := u.editTool == tb.id
		if sel {
			v = "primary"
		}
		stripLeft = append(stripLeft, liveNode("edit.tool."+tb.id, pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    tb.label,
			Icon:     tb.icon,
			IconOnly: true,
			Variant:  v,
			Selected: sel,
			Width:    36,
			Height:   36,
			Tooltip:  tb.label,
		}))
	}

	stripRight := []pluginapi.UINode{
		liveNode("btn.edit_undo", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("edit.undo"),
			Icon:     "undo",
			IconOnly: true,
			Variant:  "ghost",
			Width:    36,
			Height:   36,
			Disabled: !it.Edits.CanUndo() || u.running,
			Tooltip:  u.t("edit.undo"),
		}),
		liveNode("btn.edit_redo", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("edit.redo"),
			Icon:     "redo",
			IconOnly: true,
			Variant:  "ghost",
			Width:    36,
			Height:   36,
			Disabled: !it.Edits.CanRedo() || u.running,
			Tooltip:  u.t("edit.redo"),
		}),
		liveNode("btn.edit_compare", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("edit.compare"),
			Variant:  boolVariant(u.editCompare),
			Selected: u.editCompare,
			Height:   32,
		}),
		liveNode("btn.edit_reset", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("edit.reset"),
			Variant:  "ghost",
			Height:   32,
			Disabled: (!it.Edits.HasEdits() && len(u.pendingMaskStrokes) == 0) || u.running,
		}),
	}

	actionStrip := liveNode("edit.action_strip", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:         6,
		Padding:     6,
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 1, 0},
		BorderToken: "quiet",
		Justify:     "between",
		Align:       "center",
		Wrap:        true,
	},
		liveNode("edit.tool_group", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 4, Wrap: true, Align: "center", NoFillWidth: true}, stripLeft...),
		liveNode("edit.hist_group", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 4, Align: "center", NoFillWidth: true}, stripRight...),
	)

	aw := max(int(u.afterW), 160)
	ah := max(int(u.afterH), 160)
	var ops []pluginapi.UICanvasOp
	if u.afterTransparent {
		ops = append(ops, u.buildCheckerOps(float64(aw), float64(ah))...)
	}
	previewSrc := ""
	if u.editHoldOriginal && u.beforePreview != "" {
		previewSrc = "asset:" + u.beforePreview
	} else if u.afterPreview != "" {
		previewSrc = "asset:" + u.afterPreview
	} else if u.beforePreview != "" {
		previewSrc = "asset:" + u.beforePreview
	}
	if previewSrc != "" {
		ops = append(ops, pluginapi.UICanvasOp{
			Kind: "image",
			Src:  previewSrc,
			X:    0,
			Y:    0,
			W:    float64(aw),
			H:    float64(ah),
		})
	}

	// Render pending Object Eraser or AI Prompt strokes with downsampling to stay well within MaxUICanvasOps.
	if u.editTool == "ai_prompt" && u.promptMaskMode {
		for _, st := range u.pendingPromptMaskStrokes {
			if len(st.Points) == 0 {
				continue
			}
			pts := downsampleNormPoints(st.Points, float64(aw), float64(ah), 128)
			if len(pts) < 4 {
				pts = append(pts, pts[0]+0.5, pts[1]+0.5)
			}
			col := "#4A5D4588"
			if st.Eraser {
				col = "#F7F9F3AA"
			}
			ops = append(ops, pluginapi.UICanvasOp{
				Kind:   "stroke_path",
				Color:  col,
				Width:  clampFloat(st.DiameterFrac*float64(min(aw, ah)), 2.0, 256.0),
				Points: pts,
			})
		}
	} else {
		for _, st := range u.pendingMaskStrokes {
			if len(st.Points) == 0 {
				continue
			}
			pts := downsampleNormPoints(st.Points, float64(aw), float64(ah), 128)
			if len(pts) < 4 {
				pts = append(pts, pts[0]+0.5, pts[1]+0.5)
			}
			col := "#C8282888"
			if st.Eraser {
				col = "#F7F9F3AA"
			}
			ops = append(ops, pluginapi.UICanvasOp{
				Kind:   "stroke_path",
				Color:  col,
				Width:  clampFloat(st.DiameterFrac*float64(min(aw, ah)), 2.0, 256.0),
				Points: pts,
			})
		}
	}

	// Render clone source crosshair when Clone Stamp is active.
	if u.editTool == "clone" && u.editCloneSrc != nil {
		cx := u.editCloneSrc.X * float64(aw)
		cy := u.editCloneSrc.Y * float64(ah)
		ops = append(ops,
			pluginapi.UICanvasOp{Kind: "line", Color: "#FFFFFF", X: max(0, cx-10), Y: cy, W: 20, Width: 3},
			pluginapi.UICanvasOp{Kind: "line", Color: "#D93829", X: max(0, cx-8), Y: cy, W: 16, Width: 2},
			pluginapi.UICanvasOp{Kind: "rect", Color: "#D93829", X: max(0, cx-1), Y: max(0, cy-8), W: 2, H: 16},
		)
	}

	// Draggable text overlays when Text tool is selected.
	var canvasChildren []pluginapi.UINode
	if u.editTool == "text" {
		for _, op := range it.Edits.ActiveOps() {
			if op.Kind != imgproc.EditOpText || op.Text == nil {
				continue
			}
			rc := op.Text.Rect.Clamp()
			canvasChildren = append(canvasChildren, liveNode("edit.text."+op.ID, pluginapi.UINodeDraggable, pluginapi.UIDraggableProps{
				X:         rc.X * float64(aw),
				Y:         rc.Y * float64(ah),
				Width:     max(int(math.Round(rc.W*float64(aw))), 48),
				Height:    max(int(math.Round(rc.H*float64(ah))), 28),
				BoundW:    aw,
				BoundH:    ah,
				Selected:  u.editTextSelectedID == op.ID,
				Resizable: true,
				Handles:   "se",
			}))
		}
	}

	interactive, clickable, dragMode, brushCol, brushW := u.editCanvasInteractionProps(aw, ah)
	editCanvas := liveNode("edit.canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
		Width:       aw,
		Height:      ah,
		Surface:     "paper",
		BorderWidth: 1,
		BorderToken: "quiet",
		Interactive: interactive,
		Clickable:   clickable,
		DragMode:    dragMode,
		BrushColor:  brushCol,
		BrushWidth:  brushW,
		Ops:         ops,
	}, canvasChildren...)

	editCard := liveNode("edit.main.card", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:         6,
		Padding:     10,
		Surface:     "paper",
		BorderSize:  1,
		BorderToken: "accent",
		NoFillWidth: true,
		Align:       "center",
	},
		liveNode("edit.main.hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:     8,
			Justify: "between",
			Align:   "center",
			Wrap:    true,
		},
			liveNode("edit.main.title", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("edit.canvas_title"),
				FontSize:   11,
				FontWeight: 700,
				Variant:    "accent",
				SingleLine: true,
				Grow:       true,
			}),
			liveNode("edit.main.meta", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        safeUIText(fmt.Sprintf("%dx%d • %d %s", it.Width, it.Height, len(it.Edits.ActiveOps()), u.t("edit.ops_count")), 120),
				FontSize:    11,
				Variant:     "muted",
				TabularNums: true,
				SingleLine:  true,
			}),
			liveNode("btn.edit_peek_orig", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("edit.peek_original"),
				Variant:  boolVariant(u.editHoldOriginal),
				Selected: u.editHoldOriginal,
				Height:   36,
			}),
			liveNode("btn.fullscreen_after", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("preview.fullscreen_after"),
				Icon:     "maximize",
				IconOnly: true,
				Variant:  "ghost",
				Width:    36,
				Height:   36,
				Tooltip:  u.t("preview.fullscreen_after"),
			}),
		),
		editCanvas,
	)

	var stageBody pluginapi.UINode
	if u.editCompare {
		bw := max(int(u.beforeW), 160)
		bh := max(int(u.beforeH), 160)
		beforeSrc := ""
		if u.beforePreview != "" {
			beforeSrc = "asset:" + u.beforePreview
		}
		beforeCard := liveNode("edit.before.card", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Gap:         6,
			Padding:     10,
			Surface:     "paper",
			BorderSize:  1,
			BorderToken: "quiet",
			NoFillWidth: true,
			Align:       "center",
		},
			liveNode("edit.before.title", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("preview.before_title"),
				FontSize:   11,
				FontWeight: 700,
				SingleLine: true,
			}),
			liveNode("edit.before.canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
				Width:       bw,
				Height:      bh,
				Src:         beforeSrc,
				Surface:     "paper",
				BorderWidth: 1,
				BorderToken: "quiet",
			}),
		)
		stageBody = liveNode("edit.compare_pair", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:         16,
			Justify:     "center",
			Align:       "center",
			NoFillWidth: true,
		}, editCard, beforeCard)
	} else {
		stageBody = editCard
	}

	zoomLabel := u.t("preview.zoom_fit")
	if diff := u.previewZoom - 1.0; diff < -0.01 || diff > 0.01 {
		zoomLabel = fmt.Sprintf("%.0f%%", u.previewZoom*100)
	}
	navRow := liveNode("preview.nav", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:         10,
		Justify:     "center",
		Align:       "center",
		Wrap:        true,
		NoFillWidth: true,
		PaddingV:    6,
		PaddingH:    12,
		Surface:     "paper",
		BorderSize:  1,
	},
		liveNode("preview.filename", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       safeUIText(u.previewMetaLineLocked(), 256),
			Variant:    "muted",
			FontSize:   12,
			SingleLine: true,
		}),
		liveNode("btn.zoom_out", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("preview.zoom_out"),
			Icon:     "zoom-out",
			IconOnly: true,
			Variant:  "ghost",
			Height:   36,
			Width:    36,
			Disabled: u.previewZoom <= minPreviewZoom+0.01,
			Tooltip:  u.t("preview.zoom_out"),
		}),
		liveNode("btn.zoom_fit", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: zoomLabel, Variant: "ghost", Height: 36}),
		liveNode("btn.zoom_in", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("preview.zoom_in"),
			Icon:     "zoom-in",
			IconOnly: true,
			Variant:  "ghost",
			Height:   36,
			Width:    36,
			Disabled: u.previewZoom >= maxPreviewZoom-0.01,
			Tooltip:  u.t("preview.zoom_in"),
		}),
	)

	stageChildren := []pluginapi.UINode{actionStrip}
	if u.editPreviewErr != "" {
		stageChildren = append(stageChildren, statusBox("edit.error", "danger", u.t("status.error", u.editPreviewErr)))
	}
	stageChildren = append(stageChildren, stageBody, navRow)

	return liveNode("stage.scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
		Gap:         12,
		Padding:     14,
		Surface:     "ground",
		Fill:        true,
		Grow:        true,
		ScrollBoth:  true,
		TrackScroll: true,
		Justify:     "start",
		Align:       "center",
	}, stageChildren...)
}

func (u *LiveUI) editCanvasInteractionProps(aw, ah int) (interactive, clickable bool, dragMode, brushCol string, brushW float64) {
	if u.editEyedropper {
		return false, true, "", "", 0
	}
	brushW = clampFloat(float64(u.editBrushSize), 2, 128)
	alphaByte := clampInt(int(math.Round(float64(u.editOpacity)*2.55)), 16, 255)
	hexBase := u.editColorHex
	if len(hexBase) != 7 {
		hexBase = "#D93829"
	}
	colWithAlpha := fmt.Sprintf("%s%02X", hexBase, alphaByte)

	switch u.editTool {
	case "eraser":
		col := "#C8282888"
		if u.editMaskEraser {
			col = "#F7F9F3AA"
		}
		return true, false, "stroke", col, brushW
	case "ai_prompt":
		if !u.promptMaskMode {
			return false, false, "", "", 0
		}
		col := "#4A5D4588"
		if u.editMaskEraser {
			col = "#F7F9F3AA"
		}
		return true, false, "stroke", col, brushW
	case "brush":
		if u.editBrushMode == imgproc.BrushEraseAlpha || u.editBrushMode == imgproc.BrushEraseRestore {
			return true, false, "stroke", "#F7F9F3AA", brushW
		}
		if u.editBrushMode == imgproc.BrushHighlighter {
			return true, false, "stroke", hexBase + "70", brushW
		}
		return true, false, "stroke", colWithAlpha, brushW
	case "clone":
		if u.editClonePicking || u.editCloneSrc == nil {
			return false, true, "", "", 0
		}
		return true, false, "stroke", "#4A5D4588", brushW
	case "fill":
		if u.editFillMode == "bucket" {
			return false, true, "", "", 0
		}
		return false, false, "", "", 0
	case "redact":
		if u.editRedactRegion == "brush" {
			return true, false, "stroke", "#1F282288", brushW
		}
		return true, false, "rect", "#1F282288", 2
	case "shape":
		dm := string(u.editShapeKind)
		if dm == "" {
			dm = "arrow"
		}
		return true, false, dm, colWithAlpha, clampFloat(float64(u.editShapeStroke), 2, 24)
	case "callout":
		return false, true, "", "", 0
	default:
		_ = aw
		_ = ah
		return false, false, "", "", 0
	}
}

func (u *LiveUI) editToolTitleLocked() string {
	switch u.editTool {
	case "ai_prompt":
		return u.t("edit.tool_ai_prompt")
	case "brush":
		return u.t("edit.tool_brush")
	case "fill":
		return u.t("edit.tool_fill")
	case "text":
		return u.t("edit.tool_text")
	case "callout":
		return u.t("edit.tool_callout")
	case "redact":
		return u.t("edit.tool_redact")
	case "shape":
		return u.t("edit.tool_shape")
	case "clone":
		return u.t("edit.tool_clone")
	case "adjust":
		return u.t("edit.tool_adjust")
	case "watermark":
		return u.t("edit.tool_watermark")
	default:
		return u.t("edit.tool_eraser")
	}
}

func downsampleNormPoints(pts []imgproc.PointNorm, w, h float64, maxPairs int) []float64 {
	if len(pts) == 0 || maxPairs <= 0 {
		return nil
	}
	step := 1
	if len(pts) > maxPairs {
		step = (len(pts) + maxPairs - 1) / maxPairs
	}
	out := make([]float64, 0, min(len(pts), maxPairs)*2)
	for i := 0; i < len(pts); i += step {
		out = append(out, pts[i].X*w, pts[i].Y*h)
	}
	last := pts[len(pts)-1]
	if len(pts) > 1 && (len(pts)-1)%step != 0 {
		out = append(out, last.X*w, last.Y*h)
	}
	return out
}
