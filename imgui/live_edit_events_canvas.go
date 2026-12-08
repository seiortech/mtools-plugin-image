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
	default:
		if handled, r, d := u.handleEditToolEventLocked(event, it, session); handled {
			return true, r, d
		}
	}

	if handled, r, d := u.handlePromptEventLocked(event, session); handled {
		return true, r, d
	}
	return false, false, -1
}
