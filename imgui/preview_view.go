package imgui

import (
	"fmt"
	"strings"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildPreviewPaneLocked() pluginapi.UINode {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		emptyW := 440
		if u.viewportW > 0 && int(u.viewportW)-48 < emptyW {
			emptyW = max(int(u.viewportW)-48, 220)
		}
		return liveNode("empty.wrap", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Fill:    true,
			Grow:    true,
			Surface: "ground",
			Justify: "center",
			Align:   "center",
			Padding: 24,
		},
			liveNode("empty.state", pluginapi.UINodeEmpty, pluginapi.UIEmptyProps{
				Title:       u.t("empty.title"),
				Subtitle:    u.t("empty.subtitle"),
				Icon:        "image",
				IconSize:    36,
				Width:       emptyW,
				BorderWidth: 3,
				Shadow:      [2]int{5, 5},
				ActionLabel: u.t("empty.cta"),
				PickFile: &pluginapi.UIFilePickerProps{
					Label:      u.t("empty.cta"),
					Mode:       "open",
					Extensions: imageExtensions,
					Multiple:   true,
				},
			}),
		)
	}

	if u.activeTab == "edit" {
		return u.buildEditStageLocked()
	}

	item := u.items[u.selectedIdx]
	bw := max(int(u.beforeW), 120)
	bh := max(int(u.beforeH), 120)
	aw := max(int(u.afterW), 120)
	ah := max(int(u.afterH), 120)

	// Left Card: AFTER (Output Preview)
	var afterOps []pluginapi.UICanvasOp
	if u.afterTransparent {
		afterOps = append(afterOps, u.buildCheckerOps(float64(aw), float64(ah))...)
	}
	if u.afterPreview != "" {
		afterOps = append(afterOps, pluginapi.UICanvasOp{
			Kind: "image",
			Src:  "asset:" + u.afterPreview,
			X:    0,
			Y:    0,
			W:    float64(aw),
			H:    float64(ah),
		})
	}
	afterCard := liveNode("preview.after.card", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:         8,
		Padding:     12,
		Surface:     "paper",
		BorderSize:  2,
		BorderToken: "accent",
		Shadow:      [2]int{4, 4},
		NoFillWidth: true,
		Align:       "center",
	},
		liveNode("preview.after.hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:     8,
			Justify: "between",
			Align:   "center",
			Wrap:    true,
		},
			liveNode("preview.after.title", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("preview.after_title"),
				FontSize:   11,
				FontWeight: 700,
				Variant:    "accent",
				SingleLine: true,
				Grow:       true,
			}),
			liveNode("preview.after.meta", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        safeUIText(u.afterSummary, 256),
				FontSize:    11,
				Variant:     "muted",
				TabularNums: true,
				SingleLine:  true,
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
		liveNode("preview.after.canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
			Width:       aw,
			Height:      ah,
			Surface:     "paper",
			BorderWidth: 1,
			BorderToken: "quiet",
			Clickable:   true,
			Ops:         afterOps,
		}),
	)

	// Right Card: BEFORE (Original + interactive Crop Box in resize_crop mode)
	var beforeOps []pluginapi.UICanvasOp
	var beforeChildren []pluginapi.UINode
	if u.activeTab == "resize_crop" {
		c := item.Crop.Clamp()
		cx := c.X * float64(bw)
		cy := c.Y * float64(bh)
		cw := max(c.W*float64(bw), 24)
		ch := max(c.H*float64(bh), 24)
		keepAspect, aspectRatio := cropAspectRatio(u.cropAspect)
		beforeOps = buildCropDimOps(cx, cy, cw, ch)
		beforeChildren = append(beforeChildren, liveNode("crop.box", pluginapi.UINodeDraggable, pluginapi.UIDraggableProps{
			X:             cx,
			Y:             cy,
			Width:         int(cw),
			Height:        int(ch),
			BoundW:        bw,
			BoundH:        bh,
			Selected:      true,
			Resizable:     true,
			Handles:       "all",
			KeepAspect:    keepAspect,
			AspectRatio:   aspectRatio,
			ShowLockBadge: keepAspect,
		}))
	}

	beforeSrc := ""
	if u.beforePreview != "" {
		beforeSrc = "asset:" + u.beforePreview
	}
	beforeMeta := fmt.Sprintf("%dx%d • %s", item.Width, item.Height, humanBytes(item.SizeBytes))
	if item.Format != "" {
		beforeMeta = strings.ToUpper(string(item.Format)) + " • " + beforeMeta
	}

	beforeCard := liveNode("preview.before.card", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:         8,
		Padding:     12,
		Surface:     "paper",
		BorderSize:  2,
		BorderToken: "ink",
		Shadow:      [2]int{4, 4},
		NoFillWidth: true,
		Align:       "center",
	},
		liveNode("preview.before.hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:     8,
			Justify: "between",
			Align:   "center",
			Wrap:    true,
		},
			liveNode("preview.before.title", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("preview.before_title"),
				FontSize:   11,
				FontWeight: 700,
				SingleLine: true,
				Grow:       true,
			}),
			liveNode("preview.before.meta", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        beforeMeta,
				FontSize:    11,
				Variant:     "muted",
				TabularNums: true,
				SingleLine:  true,
			}),
			liveNode("btn.fullscreen_before", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("preview.fullscreen_before"),
				Icon:     "maximize",
				IconOnly: true,
				Variant:  "ghost",
				Width:    36,
				Height:   36,
				Tooltip:  u.t("preview.fullscreen_before"),
			}),
		),
		liveNode("preview.before.canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
			Width:       bw,
			Height:      bh,
			Src:         beforeSrc,
			Surface:     "paper",
			BorderWidth: 1,
			BorderToken: "quiet",
			Clickable:   u.activeTab != "resize_crop",
			Ops:         beforeOps,
		}, beforeChildren...),
	)

	singleMode := u.compareMode == "single" || (u.viewportW > 0 && u.viewportW < 1050 && u.compareMode != "split")
	var pairChildren []pluginapi.UINode
	if u.peekOriginal {
		pairChildren = []pluginapi.UINode{beforeCard}
	} else if singleMode {
		if u.activeTab == "resize_crop" {
			pairChildren = []pluginapi.UINode{beforeCard}
		} else {
			pairChildren = []pluginapi.UINode{afterCard}
		}
	} else {
		pairChildren = []pluginapi.UINode{afterCard, beforeCard}
	}

	stageChildren := []pluginapi.UINode{
		liveNode("preview.pair", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:         16,
			Justify:     "center",
			Align:       "center",
			Wrap:        u.viewportW > 0 && u.viewportW < 1050,
			NoFillWidth: true,
		}, pairChildren...),
	}

	var navChildren []pluginapi.UINode
	if len(u.items) > 1 {
		navChildren = append(navChildren,
			liveNode("nav.prev_image", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("preview.prev"),
				Icon:     "chevron-left",
				Variant:  "secondary",
				Height:   30,
				Disabled: u.selectedIdx <= 0,
			}),
			liveNode("preview.filename", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        safeUIText(fmt.Sprintf("%s (%d / %d)", item.Name, u.selectedIdx+1, len(u.items)), 256),
				FontSize:    12,
				FontWeight:  600,
				TabularNums: true,
				SingleLine:  true,
				PaddingH:    8,
			}),
			liveNode("nav.next_image", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("preview.next"),
				Icon:     "chevron-right",
				Variant:  "secondary",
				Height:   30,
				Disabled: u.selectedIdx >= len(u.items)-1,
			}),
		)
	} else {
		navChildren = append(navChildren,
			liveNode("preview.filename", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       safeUIText(u.previewMetaLineLocked(), 256),
				Variant:    "muted",
				FontSize:   12,
				SingleLine: true,
			}),
		)
	}

	zoomLabel := u.t("preview.zoom_fit")
	if mathAbs := u.previewZoom - 1.0; mathAbs < -0.01 || mathAbs > 0.01 {
		zoomLabel = fmt.Sprintf("%.0f%%", u.previewZoom*100)
	}
	navChildren = append(navChildren,
		liveNode("preview.zoom_sep", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Width:       1,
			Height:      20,
			Surface:     "ground",
			NoFillWidth: true,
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
		liveNode("btn.zoom_fit", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   zoomLabel,
			Variant: "ghost",
			Height:  36,
		}),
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
		liveNode("preview.fs_sep", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Width:       1,
			Height:      20,
			Surface:     "ground",
			NoFillWidth: true,
		}),
		liveNode("btn.compare_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("preview.compare_toggle"),
			Variant:  "secondary",
			Selected: singleMode,
			Height:   36,
		}),
		liveNode("btn.peek_original", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("preview.peek_original"),
			Variant:  "secondary",
			Selected: u.peekOriginal,
			Height:   36,
		}),
		liveNode("btn.fullscreen_both", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("preview.fullscreen_both"),
			Icon:    "maximize",
			Variant: "secondary",
			Height:  36,
			Tooltip: u.t("preview.fullscreen_tooltip"),
		}),
	)

	stageChildren = append(stageChildren, liveNode("preview.nav", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:         10,
		Justify:     "center",
		Align:       "center",
		Wrap:        true,
		NoFillWidth: true,
		PaddingV:    6,
		PaddingH:    12,
		Surface:     "paper",
		BorderSize:  1,
		Shortcuts:   []string{"Alt+ArrowLeft", "Alt+ArrowRight"},
	}, navChildren...))

	return liveNode("stage.scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
		Gap:         14,
		Padding:     16,
		Surface:     "ground",
		Fill:        true,
		Grow:        true,
		ScrollBoth:  true,
		TrackScroll: true,
		Justify:     "center",
		Align:       "center",
	}, stageChildren...)
}

func (u *LiveUI) previewMetaLineLocked() string {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		return ""
	}
	item := u.items[u.selectedIdx]
	metaLine := fmt.Sprintf("%s • %dx%d • %s", item.Name, item.Width, item.Height, humanBytes(item.SizeBytes))
	if item.Meta.Camera != "" {
		metaLine += " • " + item.Meta.Camera
	}
	return metaLine
}

func (u *LiveUI) buildFullscreenDialogLocked() pluginapi.UINode {
	item := u.items[u.selectedIdx]
	modeVariant := func(m string) string {
		if u.fullscreenMode == m {
			return "primary"
		}
		return "secondary"
	}

	var controlChildren []pluginapi.UINode
	controlChildren = append(controlChildren,
		liveNode("fullscreen.mode_bar", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:         4,
			Align:       "center",
			NoFillWidth: true,
		},
			liveNode("btn.fs_mode_both", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("preview.fs_both"),
				Variant:  modeVariant("both"),
				Selected: u.fullscreenMode == "both",
				Height:   32,
			}),
			liveNode("btn.fs_mode_after", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("preview.fs_after"),
				Variant:  modeVariant("after"),
				Selected: u.fullscreenMode == "after",
				Height:   32,
			}),
			liveNode("btn.fs_mode_before", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("preview.fs_before"),
				Variant:  modeVariant("before"),
				Selected: u.fullscreenMode == "before",
				Height:   32,
			}),
		),
	)

	if len(u.items) > 1 {
		controlChildren = append(controlChildren,
			liveNode("fullscreen.stepper", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Surface:     "paper",
				BorderSize:  1,
				PaddingH:    4,
				PaddingV:    2,
				Gap:         4,
				Align:       "center",
				NoFillWidth: true,
			},
				liveNode("btn.fs_prev_image", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("preview.prev"),
					Icon:     "chevron-left",
					IconOnly: true,
					Variant:  "ghost",
					Height:   36,
					Width:    36,
					Disabled: u.selectedIdx <= 0,
					Tooltip:  u.t("preview.prev"),
				}),
				liveNode("lbl.fs_image_pos", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:        fmt.Sprintf("%d / %d", u.selectedIdx+1, len(u.items)),
					FontSize:    12,
					FontWeight:  600,
					SingleLine:  true,
					TabularNums: true,
					PaddingH:    6,
				}),
				liveNode("btn.fs_next_image", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("preview.next"),
					Icon:     "chevron-right",
					IconOnly: true,
					Variant:  "ghost",
					Height:   36,
					Width:    36,
					Disabled: u.selectedIdx >= len(u.items)-1,
					Tooltip:  u.t("preview.next"),
				}),
			),
		)
	}

	fsZoomLabel := u.t("preview.zoom_fit")
	if diff := u.fullscreenZoom - 1.0; diff < -0.01 || diff > 0.01 {
		fsZoomLabel = fmt.Sprintf("%.0f%%", u.fullscreenZoom*100)
	}
	controlChildren = append(controlChildren,
		liveNode("fullscreen.zoom_bar", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:         6,
			Align:       "center",
			NoFillWidth: true,
		},
			liveNode("btn.fs_zoom_out", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("preview.zoom_out"),
				Icon:     "zoom-out",
				IconOnly: true,
				Variant:  "ghost",
				Height:   36,
				Width:    36,
				Disabled: u.fullscreenZoom <= minPreviewZoom+0.01,
				Tooltip:  u.t("preview.zoom_out"),
			}),
			liveNode("btn.fs_zoom_fit", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   fsZoomLabel,
				Variant: "ghost",
				Height:  36,
			}),
			liveNode("btn.fs_zoom_in", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("preview.zoom_in"),
				Icon:     "zoom-in",
				IconOnly: true,
				Variant:  "ghost",
				Height:   36,
				Width:    36,
				Disabled: u.fullscreenZoom >= maxFullscreenZoom-0.01,
				Tooltip:  u.t("preview.zoom_in"),
			}),
		),
	)

	controlsRow := liveNode("fullscreen.controls", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:         8,
		Justify:     "between",
		Align:       "center",
		Wrap:        true,
		PaddingH:    8,
		PaddingV:    6,
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 1, 0},
		BorderToken: "quiet",
		Shortcuts:   []string{"Escape", "ArrowLeft", "ArrowRight", "=", "-", "0", "1", "2", "3", "f"},
	}, controlChildren...)

	var stageContent pluginapi.UINode
	switch u.fullscreenMode {
	case "after":
		stageContent = u.buildFullscreenAfterCardLocked()
	case "before":
		stageContent = u.buildFullscreenBeforeCardLocked(item)
	default:
		stageContent = liveNode("fullscreen.pair", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:         16,
			Justify:     "center",
			Align:       "center",
			NoFillWidth: true,
		},
			u.buildFullscreenAfterCardLocked(),
			u.buildFullscreenBeforeCardLocked(item),
		)
	}

	scrollStage := liveNode("fullscreen.scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
		Gap:         12,
		Padding:     12,
		Surface:     "ground",
		Grow:        true,
		ScrollBoth:  true,
		TrackScroll: true,
		Justify:     "center",
		Align:       "center",
	}, stageContent)

	return liveNode("fullscreen.dialog", pluginapi.UINodeDialog, pluginapi.UIDialogProps{
		Title:       u.t("preview.fs_title"),
		Subtitle:    safeUIText(u.previewMetaLineLocked(), 256),
		Open:        true,
		Blocking:    false,
		Width:       4096,
		MaxWidth:    4096,
		BorderWidth: 3,
		Shadow:      [2]int{6, 6},
		Padding:     12,
	}, controlsRow, scrollStage)
}

func (u *LiveUI) buildFullscreenAfterCardLocked() pluginapi.UINode {
	aw := max(int(u.fsAfterW), 160)
	ah := max(int(u.fsAfterH), 160)
	var afterOps []pluginapi.UICanvasOp
	if u.afterTransparent {
		afterOps = append(afterOps, u.buildCheckerOps(float64(aw), float64(ah))...)
	}
	if u.afterPreview != "" {
		afterOps = append(afterOps, pluginapi.UICanvasOp{
			Kind: "image",
			Src:  "asset:" + u.afterPreview,
			X:    0,
			Y:    0,
			W:    float64(aw),
			H:    float64(ah),
		})
	}
	return liveNode("fullscreen.after.card", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:         6,
		Padding:     8,
		Surface:     "paper",
		BorderSize:  1,
		BorderToken: "quiet",
		NoFillWidth: true,
		Align:       "center",
	},
		liveNode("fullscreen.after.hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:     8,
			Justify: "between",
			Align:   "center",
			Wrap:    true,
		},
			liveNode("fullscreen.after.title", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("preview.fs_after"),
				FontSize:   11,
				FontWeight: 700,
				Variant:    "accent",
				SingleLine: true,
			}),
			liveNode("fullscreen.after.meta", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        safeUIText(u.afterSummary, 256),
				FontSize:    11,
				Variant:     "muted",
				TabularNums: true,
				SingleLine:  true,
			}),
		),
		liveNode("fullscreen.after.canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
			Width:       aw,
			Height:      ah,
			Surface:     "paper",
			BorderWidth: 1,
			BorderToken: "quiet",
			Ops:         afterOps,
		}),
	)
}

func (u *LiveUI) buildFullscreenBeforeCardLocked(item imgproc.ImageItem) pluginapi.UINode {
	bw := max(int(u.fsBeforeW), 160)
	bh := max(int(u.fsBeforeH), 160)
	var beforeOps []pluginapi.UICanvasOp
	if u.activeTab == "resize_crop" {
		c := item.Crop.Clamp()
		cx := c.X * float64(bw)
		cy := c.Y * float64(bh)
		cw := max(c.W*float64(bw), 24)
		ch := max(c.H*float64(bh), 24)
		beforeOps = buildCropStaticOps(cx, cy, cw, ch)
	}
	beforeSrc := ""
	if u.beforePreview != "" {
		beforeSrc = "asset:" + u.beforePreview
	}
	beforeMeta := fmt.Sprintf("%dx%d • %s", item.Width, item.Height, humanBytes(item.SizeBytes))
	if item.Format != "" {
		beforeMeta = strings.ToUpper(string(item.Format)) + " • " + beforeMeta
	}
	return liveNode("fullscreen.before.card", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:         6,
		Padding:     8,
		Surface:     "paper",
		BorderSize:  1,
		BorderToken: "quiet",
		NoFillWidth: true,
		Align:       "center",
	},
		liveNode("fullscreen.before.hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:     8,
			Justify: "between",
			Align:   "center",
			Wrap:    true,
		},
			liveNode("fullscreen.before.title", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("preview.fs_before"),
				FontSize:   11,
				FontWeight: 700,
				SingleLine: true,
			}),
			liveNode("fullscreen.before.meta", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        beforeMeta,
				FontSize:    11,
				Variant:     "muted",
				TabularNums: true,
				SingleLine:  true,
			}),
		),
		liveNode("fullscreen.before.canvas", pluginapi.UINodeCanvas, pluginapi.UICanvasProps{
			Width:       bw,
			Height:      bh,
			Src:         beforeSrc,
			Surface:     "paper",
			BorderWidth: 1,
			BorderToken: "quiet",
			Ops:         beforeOps,
		}),
	)
}
