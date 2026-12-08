package imgui

import (
	"fmt"
	"math"
	"strings"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildEditControlsLocked() []pluginapi.UINode {
	nodes := []pluginapi.UINode{
		liveNode("edit.tool_hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       u.editToolTitleLocked(),
			FontSize:   14,
			FontWeight: 700,
		}),
	}

	switch u.editTool {
	case "ai_prompt":
		nodes = append(nodes, u.buildAIPromptControlsLocked()...)

	case "eraser":
		nodes = append(nodes,
			liveNode("edit.inpaint_engine", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.inpaint_engine"),
				Value: string(u.editInpaintEngine),
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Value: string(imgproc.InpaintEngineTelea), Label: u.t("edit.engine_telea")},
					{Value: string(imgproc.InpaintEnginePatchMatch), Label: u.t("edit.engine_patchmatch")},
					{Value: string(imgproc.InpaintEngineAI), Label: u.t("edit.engine_ai")},
				},
			}),
		)
		if u.editInpaintEngine == imgproc.InpaintEngineAI {
			if !u.inpaintModelReady {
				descKey := "inpaint.ai_missing_desc"
				if u.inpaintModelFound && !u.inpaintRuntimeFound {
					descKey = "inpaint.ai_missing_runtime_desc"
				} else if !u.inpaintModelFound && u.inpaintRuntimeFound {
					descKey = "inpaint.ai_missing_model_desc"
				}
				dlActions := []pluginapi.UINode{
					liveNode("btn.inpaint_dl_lama", pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:    u.t("inpaint.dl_lama"),
						Variant:  "primary",
						Disabled: u.downloadingInpaint,
					}),
					liveNode("btn.inpaint_dl_migan", pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:    u.t("inpaint.dl_migan"),
						Variant:  "secondary",
						Disabled: u.downloadingInpaint,
					}),
					liveNode("btn.inpaint_locate", pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:   u.t("bg.ai_locate"),
						Variant: "secondary",
						PickFile: &pluginapi.UIFilePickerProps{
							Label:      u.t("bg.ai_locate"),
							Mode:       "open",
							Extensions: []string{"onnx"},
						},
					}),
				}
				if !u.inpaintRuntimeFound {
					dlActions = append(dlActions, liveNode("btn.inpaint_locate_runtime", pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:   u.t("bg.ai_locate_runtime"),
						Variant: "secondary",
						PickFile: &pluginapi.UIFilePickerProps{
							Label:      u.t("bg.ai_locate_runtime"),
							Mode:       "open",
							Extensions: []string{"dylib", "so", "dll"},
						},
					}))
				}
				nodes = append(nodes,
					statusBox("inpaint.ai_banner", "accent", u.t(descKey)),
					liveNode("inpaint.ai_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Wrap: true}, dlActions...),
				)
			} else {
				nodes = append(nodes, statusBox("inpaint.ai_ok", "success", u.t("inpaint.ai_ready")))
			}
		}
		nodes = append(nodes,
			liveNode("slider.edit_brush_size", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.brush_size", u.editBrushSize),
				Value:       float64(u.editBrushSize),
				Min:         4,
				Max:         120,
				Step:        2,
				ValueSuffix: " px",
			}),
			liveNode("chk.edit_autofill", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("edit.autofill_loops"), Checked: u.editAutoFillLoops}),
			liveNode("chk.edit_autoerase", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("edit.auto_erase"), Checked: u.editAutoErase}),
			liveNode("chk.edit_mask_eraser", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("edit.mask_eraser"), Checked: u.editMaskEraser}),
			liveNode("edit.erase_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8, Wrap: true},
				liveNode("btn.edit_erase_apply", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("edit.erase_apply"),
					Variant:  "primary",
					Icon:     "wand",
					Disabled: len(u.pendingMaskStrokes) == 0 || (u.editInpaintEngine == imgproc.InpaintEngineAI && !u.inpaintModelReady) || u.running,
				}),
				liveNode("btn.edit_mask_clear", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("edit.mask_clear"),
					Variant:  "ghost",
					Disabled: len(u.pendingMaskStrokes) == 0 || u.running,
				}),
			),
		)
		if len(u.pendingMaskStrokes) == 0 {
			nodes = append(nodes, liveNode("edit.eraser_hint", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     u.t("edit.eraser_hint"),
				Variant:  "muted",
				FontSize: 12,
			}))
		}

	case "brush":
		nodes = append(nodes,
			liveNode("edit.brush_mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.brush_mode"),
				Value: string(u.editBrushMode),
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Value: string(imgproc.BrushPaint), Label: u.t("edit.brush_paint")},
					{Value: string(imgproc.BrushHighlighter), Label: u.t("edit.brush_highlight")},
					{Value: string(imgproc.BrushEraseAlpha), Label: u.t("edit.brush_erase_alpha")},
					{Value: string(imgproc.BrushEraseRestore), Label: u.t("edit.brush_erase_restore")},
				},
			}),
			liveNode("slider.edit_brush_size", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.brush_size", u.editBrushSize),
				Value:       float64(u.editBrushSize),
				Min:         4,
				Max:         120,
				Step:        2,
				ValueSuffix: " px",
			}),
			liveNode("slider.edit_opacity", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.opacity", u.editOpacity),
				Value:       float64(u.editOpacity),
				Min:         10,
				Max:         100,
				Step:        5,
				ValueSuffix: "%",
			}),
		)
		nodes = append(nodes, u.buildColorPickerControlsLocked()...)

	case "fill":
		nodes = append(nodes,
			liveNode("edit.fill_mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.fill_mode"),
				Value: u.editFillMode,
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Value: "bucket", Label: u.t("edit.fill_bucket")},
					{Value: "solid", Label: u.t("edit.fill_solid")},
					{Value: "gradient", Label: u.t("edit.fill_gradient")},
					{Value: "image", Label: u.t("edit.fill_image")},
				},
			}),
			liveNode("slider.edit_fill_tol", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label: u.t("bg.tolerance", u.editFillTolerance),
				Value: float64(u.editFillTolerance),
				Min:   1,
				Max:   100,
				Step:  1,
			}),
		)
		switch u.editFillMode {
		case "bucket":
			nodes = append(nodes,
				liveNode("chk.edit_fill_erase", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("edit.fill_erase"), Checked: u.editFillErase}),
				liveNode("edit.fill_hint", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("edit.bucket_hint"), Variant: "muted", FontSize: 12}),
			)
			nodes = append(nodes, u.buildColorPickerControlsLocked()...)
		case "solid":
			nodes = append(nodes, u.buildColorPickerControlsLocked()...)
			nodes = append(nodes, liveNode("btn.edit_fill_apply", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("edit.fill_apply"), Variant: "primary"}))
		case "gradient":
			nodes = append(nodes, u.buildColorPickerControlsLocked()...)
			nodes = append(nodes,
				liveNode("lbl.edit_color2_hex", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("bg.grad_hex2"), FontSize: 12, FontWeight: 500}),
				liveNode("edit.color2_hex", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{Placeholder: "#4A5D45", Value: u.editColor2Hex}),
				liveNode("edit.grad_angle", pluginapi.UINodeSelect, pluginapi.UISelectProps{
					Label: u.t("edit.grad_angle"),
					Value: fmt.Sprintf("%d", u.editGradAngle),
					Options: []pluginapi.SurfaceOption{
						{Value: "0", Label: "0°"},
						{Value: "45", Label: "45°"},
						{Value: "90", Label: "90°"},
						{Value: "135", Label: "135°"},
						{Value: "180", Label: "180°"},
					},
				}),
				liveNode("btn.edit_fill_apply", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("edit.fill_apply"), Variant: "primary"}),
			)
		case "image":
			nodes = append(nodes,
				liveNode("edit.bg_image_pick", pluginapi.UINodeFilePicker, pluginapi.UIFilePickerProps{
					Label:      u.t("edit.choose_backdrop"),
					Value:      safeUIText(u.editBgImagePath, 1024),
					Mode:       "open",
					Extensions: imageExtensions,
				}),
				liveNode("slider.edit_bg_blur", pluginapi.UINodeSlider, pluginapi.UISliderProps{
					Label:       u.t("edit.bg_blur", u.editBgBlur),
					Value:       float64(u.editBgBlur),
					Min:         0,
					Max:         30,
					Step:        1,
					ValueSuffix: " px",
				}),
				liveNode("btn.edit_fill_apply", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("edit.fill_apply"),
					Variant:  "primary",
					Disabled: u.editBgImagePath == "",
				}),
			)
		}

	case "text":
		nodes = append(nodes,
			liveNode("lbl.edit_text_draft", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("edit.text_label"), FontSize: 12, FontWeight: 500}),
			liveNode("edit.text_draft", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: u.t("edit.text_placeholder"),
				Value:       u.editTextDraft,
			}),
			liveNode("edit.text_font", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.text_font"),
				Value: string(u.editTextFont),
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Value: string(imgproc.FontBold), Label: "Bold"},
					{Value: string(imgproc.FontSans), Label: "Regular"},
					{Value: string(imgproc.FontItalic), Label: "Italic"},
					{Value: string(imgproc.FontMono), Label: "Mono"},
				},
			}),
			liveNode("slider.edit_text_size", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.text_size", u.editTextSize),
				Value:       float64(u.editTextSize),
				Min:         12,
				Max:         120,
				Step:        2,
				ValueSuffix: " px",
			}),
			liveNode("chk.edit_text_box", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("edit.text_box"), Checked: u.editTextHasBox}),
			liveNode("chk.edit_text_outline", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("edit.text_outline"), Checked: u.editTextOutline}),
			liveNode("btn.edit_text_add", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("edit.text_add"),
				Variant:  "primary",
				Icon:     "plus",
				Disabled: strings.TrimSpace(u.editTextDraft) == "",
			}),
		)
		nodes = append(nodes, u.buildColorPickerControlsLocked()...)

	case "callout":
		nodes = append(nodes,
			liveNode("edit.callout_hint", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     u.t("edit.callout_hint", max(u.editCalloutNext, 1)),
				Variant:  "muted",
				FontSize: 12,
			}),
			liveNode("lbl.edit_callout_text", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("edit.callout_label"), FontSize: 12, FontWeight: 500}),
			liveNode("edit.text_draft", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: u.t("edit.callout_placeholder"),
				Value:       u.editTextDraft,
			}),
		)
		nodes = append(nodes, u.buildColorPickerControlsLocked()...)

	case "redact":
		nodes = append(nodes,
			liveNode("edit.redact_mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.redact_mode"),
				Value: string(u.editRedactMode),
				Options: []pluginapi.SurfaceOption{
					{Value: string(imgproc.RedactPixelate), Label: u.t("edit.redact_pixelate")},
					{Value: string(imgproc.RedactBlur), Label: u.t("edit.redact_blur")},
				},
			}),
			liveNode("edit.redact_region", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.redact_region"),
				Value: u.editRedactRegion,
				Options: []pluginapi.SurfaceOption{
					{Value: "box", Label: u.t("edit.redact_box")},
					{Value: "brush", Label: u.t("edit.redact_brush")},
				},
			}),
			liveNode("slider.edit_redact_strength", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label: u.t("edit.redact_strength", u.editRedactStrength),
				Value: float64(u.editRedactStrength),
				Min:   4,
				Max:   40,
				Step:  2,
			}),
		)
		if u.editRedactRegion == "brush" {
			nodes = append(nodes, liveNode("slider.edit_brush_size", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.brush_size", u.editBrushSize),
				Value:       float64(u.editBrushSize),
				Min:         4,
				Max:         120,
				Step:        2,
				ValueSuffix: " px",
			}))
		}

	case "shape":
		nodes = append(nodes,
			liveNode("edit.shape_kind", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.shape_kind"),
				Value: string(u.editShapeKind),
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Value: string(imgproc.ShapeArrow), Label: u.t("edit.shape_arrow")},
					{Value: string(imgproc.ShapeRect), Label: u.t("edit.shape_rect")},
					{Value: string(imgproc.ShapeEllipse), Label: u.t("edit.shape_ellipse")},
					{Value: string(imgproc.ShapeLine), Label: u.t("edit.shape_line")},
				},
			}),
			liveNode("slider.edit_shape_stroke", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.shape_stroke", u.editShapeStroke),
				Value:       float64(u.editShapeStroke),
				Min:         2,
				Max:         24,
				Step:        1,
				ValueSuffix: " px",
			}),
			liveNode("chk.edit_shape_filled", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("edit.shape_filled"), Checked: u.editShapeFilled}),
		)
		nodes = append(nodes, u.buildColorPickerControlsLocked()...)

	case "clone":
		hint := u.t("edit.clone_hint_paint")
		if u.editCloneSrc == nil || u.editClonePicking {
			hint = u.t("edit.clone_hint_pick")
		}
		nodes = append(nodes,
			liveNode("btn.edit_clone_pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("edit.clone_pick"),
				Variant:  boolVariant(u.editClonePicking || u.editCloneSrc == nil),
				Selected: u.editClonePicking,
				Icon:     "stamp",
			}),
			liveNode("edit.clone_hint", pluginapi.UINodeText, pluginapi.UITextProps{Text: hint, Variant: "muted", FontSize: 12}),
			liveNode("slider.edit_brush_size", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.brush_size", u.editBrushSize),
				Value:       float64(u.editBrushSize),
				Min:         4,
				Max:         120,
				Step:        2,
				ValueSuffix: " px",
			}),
			liveNode("slider.edit_opacity", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.opacity", u.editOpacity),
				Value:       float64(u.editOpacity),
				Min:         10,
				Max:         100,
				Step:        5,
				ValueSuffix: "%",
			}),
		)

	case "adjust":
		it := u.currentItemLocked()
		var adj imgproc.AdjustmentsSpec
		if it != nil {
			adj = it.Edits.Adjust
		}
		presetVal := adj.Preset
		if presetVal == "" {
			presetVal = "none"
		}
		nodes = append(nodes,
			liveNode("edit.adjust_preset", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.adjust_preset"),
				Value: presetVal,
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Value: "none", Label: "None"},
					{Value: "auto", Label: "Auto Enhance"},
					{Value: "grayscale", Label: "Grayscale"},
					{Value: "sepia", Label: "Sepia"},
					{Value: "doc_scan", Label: "Document Scan"},
					{Value: "invert", Label: "Invert"},
				},
			}),
			liveNode("slider.edit_brightness", pluginapi.UINodeSlider, pluginapi.UISliderProps{Label: u.t("edit.brightness", int(adj.Brightness)), Value: adj.Brightness, Min: -100, Max: 100, Step: 5}),
			liveNode("slider.edit_contrast", pluginapi.UINodeSlider, pluginapi.UISliderProps{Label: u.t("edit.contrast", int(adj.Contrast)), Value: adj.Contrast, Min: -100, Max: 100, Step: 5}),
			liveNode("slider.edit_saturation", pluginapi.UINodeSlider, pluginapi.UISliderProps{Label: u.t("edit.saturation", int(adj.Saturation)), Value: adj.Saturation, Min: -100, Max: 100, Step: 5}),
			liveNode("slider.edit_exposure", pluginapi.UINodeSlider, pluginapi.UISliderProps{Label: u.t("edit.exposure", int(adj.Exposure)), Value: adj.Exposure, Min: -100, Max: 100, Step: 5}),
			liveNode("slider.edit_sharpen", pluginapi.UINodeSlider, pluginapi.UISliderProps{Label: u.t("edit.sharpen", int(adj.Sharpen)), Value: adj.Sharpen, Min: 0, Max: 100, Step: 5}),
			liveNode("edit.adjust_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8, Wrap: true},
				liveNode("btn.edit_adjust_reset", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("edit.adjust_reset"), Variant: "ghost"}),
				liveNode("btn.edit_apply_adjust_all", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("edit.apply_all"), Variant: "secondary", Disabled: len(u.items) <= 1}),
			),
		)

	case "watermark":
		it := u.currentItemLocked()
		var wm imgproc.WatermarkSpec
		if it != nil {
			wm = it.Edits.Watermark
		}
		if wm.Scale <= 0 {
			wm.Scale = 0.14
		}
		if wm.Opacity <= 0 {
			wm.Opacity = 0.45
		}
		if wm.Placement == "" {
			wm.Placement = "br"
		}
		nodes = append(nodes,
			liveNode("chk.edit_wm_enabled", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("edit.wm_enable"), Checked: wm.Enabled}),
			liveNode("edit.wm_kind", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.wm_kind"),
				Value: wm.Kind,
				Options: []pluginapi.SurfaceOption{
					{Value: "text", Label: "Text"},
					{Value: "logo", Label: "Logo PNG"},
				},
			}),
		)
		if wm.Kind == "logo" {
			nodes = append(nodes, liveNode("edit.wm_logo_pick", pluginapi.UINodeFilePicker, pluginapi.UIFilePickerProps{
				Label:      u.t("edit.wm_logo_pick"),
				Value:      safeUIText(wm.LogoPath, 1024),
				Mode:       "open",
				Extensions: imageExtensions,
			}))
		} else {
			nodes = append(nodes,
				liveNode("lbl.edit_wm_text", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("edit.wm_text_label"), FontSize: 12, FontWeight: 500}),
				liveNode("edit.wm_text", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Placeholder: "mtools",
					Value:       wm.Text,
				}),
			)
		}
		nodes = append(nodes,
			liveNode("edit.wm_placement", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label: u.t("edit.wm_placement"),
				Value: wm.Placement,
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Value: "br", Label: "Bottom Right"},
					{Value: "bl", Label: "Bottom Left"},
					{Value: "tr", Label: "Top Right"},
					{Value: "tl", Label: "Top Left"},
					{Value: "center", Label: "Center"},
					{Value: "tiled", Label: "Tiled"},
				},
			}),
			liveNode("slider.edit_wm_opacity", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.opacity", int(math.Round(wm.Opacity*100))),
				Value:       math.Round(wm.Opacity * 100),
				Min:         5,
				Max:         100,
				Step:        5,
				ValueSuffix: "%",
			}),
			liveNode("slider.edit_wm_scale", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.wm_scale", int(math.Round(wm.Scale*100))),
				Value:       math.Round(wm.Scale * 100),
				Min:         5,
				Max:         50,
				Step:        1,
				ValueSuffix: "%",
			}),
			liveNode("btn.edit_apply_wm_all", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("edit.apply_all"),
				Variant:  "secondary",
				Disabled: len(u.items) <= 1,
			}),
		)
	}

	// Scrollable Edit Stack Ledger (all ops up to Cursor, including hidden ones)
	if it := u.currentItemLocked(); it != nil && it.Edits.Cursor > 0 && len(it.Edits.Ops) > 0 {
		limit := min(it.Edits.Cursor, len(it.Edits.Ops))
		ops := it.Edits.Ops[:limit]
		nodes = append(nodes, dividerNode("div.edit_hist"))
		nodes = append(nodes, liveNode("edit.hist_hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       fmt.Sprintf("%s (%d)", u.t("edit.layers"), limit),
			FontSize:   13,
			FontWeight: 700,
		}))
		var histRows []pluginapi.UINode
		for i := len(ops) - 1; i >= 0; i-- {
			op := ops[i]
			visLabel := u.t("edit.layer_hide_short")
			visTip := u.t("edit.layer_hide")
			if op.Hidden {
				visLabel = u.t("edit.layer_show_short")
				visTip = u.t("edit.layer_show")
			}
			histRows = append(histRows, liveNode("edit.hist.row."+op.ID, pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:         6,
				PaddingV:    4,
				PaddingH:    6,
				Surface:     "paper",
				BorderSides: [4]int{0, 0, 1, 0},
				BorderToken: "quiet",
				Align:       "center",
			},
				liveNode("btn.edit_vis."+op.ID, pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    visLabel,
					Variant:  "ghost",
					Height:   28,
					Selected: op.Hidden,
					Disabled: u.running,
					Tooltip:  visTip,
				}),
				liveNode("edit.hist.lbl."+op.ID, pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       safeUIText(op.Label, 64),
					FontSize:   12,
					SingleLine: true,
					Grow:       true,
				}),
				liveNode("edit.hist.rm."+op.ID, pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("action.remove"),
					Icon:     "close",
					IconOnly: true,
					Variant:  "ghost",
					Width:    32,
					Height:   32,
					Disabled: u.running,
					Tooltip:  u.t("action.remove"),
				}),
			))
		}
		nodes = append(nodes, liveNode("edit.hist_scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
			Gap:    6,
			Height: 180,
		}, histRows...))
	}

	return nodes
}

func (u *LiveUI) buildColorPickerControlsLocked() []pluginapi.UINode {
	nodes := []pluginapi.UINode{
		liveNode("edit.color_hdr", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       fmt.Sprintf("%s (%s)", u.t("edit.color"), u.editColorHex),
			FontSize:   12,
			FontWeight: 700,
		}),
	}
	const (
		cols  = 7
		cellW = 40.0
		cellH = 32.0
	)
	paletteOps := make([]pluginapi.UICanvasOp, 0, len(editPaletteHexes)*2)
	for i, hex := range editPaletteHexes {
		r := i / cols
		c := i % cols
		x := float64(c) * cellW
		y := float64(r) * cellH
		if strings.EqualFold(u.editColorHex, hex) {
			paletteOps = append(paletteOps, pluginapi.UICanvasOp{
				Kind:  "rect",
				X:     x + 1,
				Y:     y + 1,
				W:     cellW - 2,
				H:     cellH - 2,
				Token: "ink",
			})
			paletteOps = append(paletteOps, pluginapi.UICanvasOp{
				Kind:  "rect",
				X:     x + 4,
				Y:     y + 4,
				W:     cellW - 8,
				H:     cellH - 8,
				Color: hex,
			})
		} else {
			paletteOps = append(paletteOps, pluginapi.UICanvasOp{
				Kind:  "rect",
				X:     x + 2,
				Y:     y + 2,
				W:     cellW - 4,
				H:     cellH - 4,
				Color: hex,
			})
		}
	}
	nodes = append(nodes, liveNode("edit.palette.canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
		Width:       280,
		Height:      64,
		Surface:     "ground",
		BorderWidth: 1,
		BorderToken: "ink",
		Clickable:   true,
		Ops:         paletteOps,
	}))

	hexVal := u.editColorHex
	if u.editColorInput != "" {
		hexVal = u.editColorInput
	}
	nodes = append(nodes,
		liveNode("lbl.edit_color_hex", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("edit.color_hex_label"), FontSize: 12, FontWeight: 500}),
		liveNode("edit.color_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Align: "center"},
			liveNode("edit.color_hex", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Placeholder: "#D93829",
				Value:       hexVal,
				Grow:        true,
			}),
			liveNode("btn.edit_eyedropper", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("edit.eyedropper"),
				Icon:     "droplet",
				IconOnly: true,
				Variant:  boolVariant(u.editEyedropper),
				Selected: u.editEyedropper,
				Width:    36,
				Height:   36,
				Tooltip:  u.t("edit.eyedropper"),
			}),
		),
	)
	if u.editColorErr != "" {
		nodes = append(nodes, statusBox("edit.color_err", "danger", u.t("status.error", u.editColorErr)))
	}
	return nodes
}

func boolVariant(b bool) string {
	if b {
		return "primary"
	}
	return "secondary"
}
