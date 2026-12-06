package imgui

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

var imageExtensions = []string{"png", "jpg", "jpeg", "webp", "avif", "svg"}

func safeUIText(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		} else if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > maxBytes {
			// Trim back to leave room for "..." (3 bytes) if needed.
			out := b.String()
			for len(out)+3 > maxBytes && len(out) > 0 {
				_, sz := utf8.DecodeLastRuneInString(out)
				out = out[:len(out)-sz]
			}
			return out + "..."
		}
		b.WriteRune(r)
	}
	return b.String()
}

func liveNode(id, kind string, props any, children ...pluginapi.UINode) pluginapi.UINode {
	var rawMap map[string]json.RawMessage
	if props != nil {
		if b, err := json.Marshal(props); err == nil {
			_ = json.Unmarshal(b, &rawMap)
		}
	}
	return pluginapi.UINode{
		ID:       id,
		Kind:     kind,
		Props:    rawMap,
		Children: children,
	}
}

func (u *LiveUI) buildTreeLocked() pluginapi.UITree {
	splitW := u.railWidth
	if u.railCollapsed {
		splitW = 48
	}
	if splitW <= 0 {
		splitW = defaultRailWidth
	}

	rootChildren := []pluginapi.UINode{
		u.buildTopBarLocked(),
		liveNode("main.split", pluginapi.UINodeSplit, pluginapi.UISplitProps{
			Axis:               "h",
			Size:               splitW,
			Min:                280,
			Max:                480,
			DefaultSize:        defaultRailWidth,
			Collapsible:        true,
			Collapsed:          u.railCollapsed,
			ResetOnDoubleClick: true,
		},
			u.buildPreviewPaneLocked(),
			u.buildRightSidebarLocked(),
		),
	}
	if u.fullscreenOpen && len(u.items) > 0 && u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
		rootChildren = append(rootChildren, u.buildFullscreenDialogLocked())
	}
	if u.localWarnOpen {
		rootChildren = append(rootChildren, u.buildLocalWarningDialogLocked())
	}
	if u.profilesModalOpen {
		rootChildren = append(rootChildren, u.buildAIProfilesDialogLocked())
	}

	root := liveNode("root.col", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:     0,
		Surface: "ground",
		Fill:    true,
		Shortcuts: []string{
			"Escape", "ArrowLeft", "ArrowRight", "=", "-", "0", "f",
			"Cmd+Z", "Ctrl+Z", "Cmd+Shift+Z", "Ctrl+Shift+Z", "Ctrl+Y",
			"[", "]", "Enter", "c",
		},
	}, rootChildren...)

	return pluginapi.UITree{
		Rev:  max(u.rev, 1),
		Root: root,
	}
}

func (u *LiveUI) buildTopBarLocked() pluginapi.UINode {
	leftGroup := liveNode("topbar.left", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:   10,
		Align: "center",
		Grow:  true,
	},
		liveNode("tab.mode", pluginapi.UINodeTabs, pluginapi.UITabsProps{
			Active:  u.activeTab,
			Compact: true,
			Tabs: []pluginapi.SurfaceOption{
				{Value: "compress", Label: u.t("tab.compress")},
				{Value: "resize_crop", Label: u.t("tab.resize_crop")},
				{Value: "strip_exif", Label: u.t("tab.strip_exif")},
				{Value: "remove_bg", Label: u.t("tab.remove_bg")},
				{Value: "edit", Label: u.t("tab.edit")},
			},
		}),
	)

	var centerChildren []pluginapi.UINode
	if len(u.items) > 1 {
		centerChildren = append(centerChildren, u.buildImageStepperLocked("topbar.stepper"))
	}
	centerGroup := liveNode("topbar.center", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:         8,
		Align:       "center",
		NoFillWidth: true,
	}, centerChildren...)

	var rightControls []pluginapi.UINode
	rightControls = append(rightControls,
		liveNode("btn.add_images", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("action.add_images"),
			Variant:  "secondary",
			Icon:     "image",
			Disabled: u.running,
			PickFile: &pluginapi.UIFilePickerProps{
				Label:      u.t("action.add_images"),
				Mode:       "open",
				Extensions: imageExtensions,
				Multiple:   true,
			},
		}),
	)
	if u.railCollapsed {
		if u.lastOutPath != "" && !u.running && filepath.IsAbs(u.lastOutPath) && len(u.lastOutPath) <= 1024 {
			rightControls = append(rightControls,
				liveNode("btn.reveal", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:       u.t("action.reveal"),
					Variant:     "ghost",
					ShellAction: "reveal",
					ShellPath:   safeUIText(u.lastOutPath, 1024),
				}),
			)
		}
		if u.running {
			rightControls = append(rightControls,
				liveNode("btn.cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("action.cancel"),
					Variant: "danger",
					Icon:    "close",
				}),
			)
		} else {
			rightControls = append(rightControls,
				liveNode("btn.run", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("action.run"),
					Variant:  "primary",
					Disabled: len(u.items) == 0,
				}),
			)
		}
	}

	toggleIcon := "collapse-right"
	toggleTip := u.t("action.collapse_panel")
	if u.railCollapsed {
		toggleIcon = "collapse-left"
		toggleTip = u.t("action.expand_panel")
	}
	rightControls = append(rightControls,
		liveNode("btn.rail_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    toggleTip,
			Icon:     toggleIcon,
			IconOnly: true,
			Variant:  "secondary",
			Width:    36,
			Height:   36,
			Tooltip:  toggleTip,
		}),
	)

	rightGroup := liveNode("topbar.right", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:         8,
		Align:       "center",
		NoFillWidth: true,
		Wrap:        true,
	}, rightControls...)

	return liveNode("toolbar.box", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		PaddingH:    16,
		PaddingV:    8,
		Gap:         8,
		Wrap:        true,
		Justify:     "between",
		Align:       "center",
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 2, 0},
	},
		leftGroup,
		centerGroup,
		rightGroup,
	)
}

func (u *LiveUI) buildImageStepperLocked(id string) pluginapi.UINode {
	return liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Surface:     "ground",
		BorderSize:  1,
		PaddingH:    4,
		PaddingV:    2,
		Gap:         4,
		Align:       "center",
		NoFillWidth: true,
	},
		liveNode("btn.prev_image", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("preview.prev"),
			Icon:     "chevron-left",
			IconOnly: true,
			Variant:  "ghost",
			Height:   36,
			Width:    36,
			Disabled: u.selectedIdx <= 0,
			Tooltip:  u.t("preview.prev"),
		}),
		liveNode("lbl.image_pos", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        fmt.Sprintf("%d / %d", u.selectedIdx+1, len(u.items)),
			FontSize:    12,
			FontWeight:  600,
			SingleLine:  true,
			TabularNums: true,
			PaddingH:    6,
		}),
		liveNode("btn.next_image", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("preview.next"),
			Icon:     "chevron-right",
			IconOnly: true,
			Variant:  "ghost",
			Height:   36,
			Width:    36,
			Disabled: u.selectedIdx >= len(u.items)-1,
			Tooltip:  u.t("preview.next"),
		}),
	)
}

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

func (u *LiveUI) buildRightSidebarLocked() pluginapi.UINode {
	if u.railCollapsed {
		return liveNode("rail.collapsed", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Width:       48,
			FillHeight:  true,
			PaddingV:    12,
			Gap:         12,
			Align:       "center",
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 0, 2},
		},
			liveNode("btn.rail_expand", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("action.expand_panel"),
				Icon:     "collapse-left",
				IconOnly: true,
				Variant:  "ghost",
				Width:    36,
				Height:   36,
				Tooltip:  u.t("action.expand_panel"),
			}),
			liveNode("rail.collapsed.ic", pluginapi.UINodeIcon, pluginapi.UIIconProps{
				Name: "image",
				Size: 18,
				Tone: "accent",
			}),
			liveNode("rail.collapsed.cnt", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        fmt.Sprintf("%d", len(u.items)),
				FontSize:    11,
				FontWeight:  700,
				TabularNums: true,
			}),
		)
	}

	var sections []pluginapi.UINode

	if u.running || u.downloadingAI || u.downloadingInpaint || u.probing {
		total := float64(max(u.progressTotal, 1))
		done := min(max(float64(u.progressDone), 0), total)
		sections = append(sections,
			liveNode("job.progress", pluginapi.UINodeProgress, pluginapi.UIProgressProps{
				Done:  done,
				Total: total,
				Label: safeUIText(u.progressMsg, 256),
			}),
		)
	}
	if u.downloadingAI || u.downloadingInpaint {
		sections = append(sections,
			liveNode("btn.cancel_download", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("action.cancel_download"),
				Variant: "danger",
				Icon:    "close",
			}),
		)
	}
	if u.statusMsg != "" {
		sections = append(sections, statusBox("job.status", "success", safeUIText(u.t("status.done", u.statusMsg), 4096)))
	}
	if u.errorMsg != "" {
		sections = append(sections, statusBox("job.error", "danger", safeUIText(u.t("status.error", u.errorMsg), 4096)))
	}

	// 1. Collapsible Image Queue
	sections = append(sections, u.buildQueueSectionLocked()...)
	sections = append(sections, dividerNode("div.queue"))

	// 2. Active Tab Controls
	switch u.activeTab {
	case "compress":
		sections = append(sections, u.buildCompressControlsLocked()...)
	case "resize_crop":
		sections = append(sections, u.buildResizeCropControlsLocked()...)
	case "strip_exif":
		sections = append(sections, u.buildStripControlsLocked()...)
	case "remove_bg":
		sections = append(sections, u.buildRemoveBGControlsLocked()...)
	case "edit":
		sections = append(sections, u.buildEditControlsLocked()...)
	}

	footerActions := []pluginapi.UINode{}
	if u.running {
		footerActions = append(footerActions, liveNode("btn.cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("action.cancel"),
			Variant: "danger",
			Icon:    "close",
			Grow:    true,
		}))
	} else {
		footerActions = append(footerActions, liveNode("btn.run", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("action.run"),
			Variant:  "primary",
			Disabled: len(u.items) == 0,
			Grow:     true,
		}))
		if u.lastOutPath != "" && filepath.IsAbs(u.lastOutPath) && len(u.lastOutPath) <= 1024 {
			footerActions = append(footerActions, liveNode("btn.reveal", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:       u.t("action.reveal"),
				Variant:     "secondary",
				ShellAction: "reveal",
				ShellPath:   safeUIText(u.lastOutPath, 1024),
			}))
		}
	}

	return liveNode("rail.container", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		FillHeight:  true,
		Gap:         0,
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 0, 2},
	},
		liveNode("rail.scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
			Surface: "paper",
			Padding: 14,
			Gap:     10,
			Grow:    true,
		}, sections...),
		liveNode("rail.footer", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Surface:     "ground",
			Padding:     12,
			Gap:         8,
			BorderSides: [4]int{2, 0, 0, 0},
			BorderToken: "ink",
		},
			liveNode("lbl.outdir", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("output.folder"),
				FontSize:   12,
				FontWeight: 700,
			}),
			liveNode("input.outdir", pluginapi.UINodeDirPicker, pluginapi.UIDirPickerProps{
				Label:    u.t("output.choose"),
				Value:    safeUIText(u.outDir, 1024),
				Disabled: u.overwrite && u.activeTab == "strip_exif",
			}),
			liveNode("rail.footer_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:   8,
				Align: "center",
				Wrap:  true,
			}, footerActions...),
		),
	)
}

func (u *LiveUI) buildQueueSectionLocked() []pluginapi.UINode {
	var totalBytes int64
	for _, it := range u.items {
		totalBytes += it.SizeBytes
	}

	toggleIcon := "chevron-down"
	if u.queueExpanded {
		toggleIcon = "chevron-up"
	}
	summaryLabel := u.t("queue.summary_empty")
	if len(u.items) > 0 {
		summaryLabel = u.t("queue.summary", len(u.items), humanBytes(totalBytes))
	}

	hdrChildren := []pluginapi.UINode{
		liveNode("btn.queue_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    summaryLabel,
			Icon:     toggleIcon,
			Variant:  "ghost",
			Grow:     true,
			Selected: u.queueExpanded,
		}),
	}
	if u.queueExpanded && len(u.items) > 0 {
		hdrChildren = append(hdrChildren, liveNode("btn.clear_all", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("action.clear"),
			Variant:  "ghost",
			Height:   28,
			Disabled: u.running,
		}))
	}

	nodes := []pluginapi.UINode{
		liveNode("queue.header", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
			Gap:     6,
		}, hdrChildren...),
	}
	if !u.queueExpanded {
		return nodes
	}

	nodes = append(nodes,
		liveNode("queue.add_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:  6,
			Wrap: true,
		},
			liveNode("btn.queue_add", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("action.add_images"),
				Icon:     "plus",
				Variant:  "secondary",
				Disabled: u.running,
				PickFile: &pluginapi.UIFilePickerProps{
					Label:      u.t("action.add_images"),
					Mode:       "open",
					Extensions: imageExtensions,
					Multiple:   true,
				},
			}),
			liveNode("btn.add_folder", pluginapi.UINodeDirPicker, pluginapi.UIDirPickerProps{
				Label:    u.t("action.add_folder"),
				Disabled: u.running,
			}),
		),
	)

	if len(u.items) == 0 {
		nodes = append(nodes, liveNode("queue.empty_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("queue.empty"),
			Variant:  "muted",
			FontSize: 12,
		}))
		return nodes
	}

	start, end := u.visibleQueueRangeLocked()
	for i := start; i < end; i++ {
		it := u.items[i]
		id := fmt.Sprintf("queue.row.%d", i)
		selected := i == u.selectedIdx
		rowSurface := "paper"
		borderToken := "quiet"
		borderSides := [4]int{0, 0, 1, 0}
		if selected {
			rowSurface = "field_support"
			borderToken = "accent"
			borderSides = [4]int{0, 0, 1, 4}
		}

		var rowChildren []pluginapi.UINode
		if thumbName, ok := u.thumbAssets.Get(it.Path); ok && thumbName != "" {
			rowChildren = append(rowChildren, liveNode(id+".thumb", pluginapi.UINodeImage, pluginapi.UIImageProps{
				Src:    "asset:" + thumbName,
				Fit:    "contain",
				Width:  32,
				Height: 32,
			}))
		} else {
			rowChildren = append(rowChildren, liveNode(id+".ic", pluginapi.UINodeIcon, pluginapi.UIIconProps{
				Name: "image",
				Size: 16,
				Tone: "muted",
			}))
		}

		badge := u.t("queue.clean")
		if it.Meta.HasPrivacyRisk() {
			badge = u.t("queue.privacy_risk")
		}
		metaTip := safeUIText(fmt.Sprintf("%dx%d • %s • %s", it.Width, it.Height, humanBytes(it.SizeBytes), badge), 256)

		rowChildren = append(rowChildren,
			liveNode(fmt.Sprintf("queue.select.%d", i), pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    safeUIText(it.Name, 120),
				Variant:  "ghost",
				Selected: selected,
				Grow:     true,
				Tooltip:  metaTip,
			}),
		)
		if oc, ok := u.itemOutcomes[caseFoldPath(it.Path)]; ok {
			badgeTone := "muted"
			badgeText := u.t("queue.outcome_skipped")
			switch oc.Status {
			case "done":
				badgeTone = "success"
				badgeText = u.t("queue.outcome_done")
			case "failed":
				badgeTone = "danger"
				badgeText = u.t("queue.outcome_failed")
			}
			rowChildren = append(rowChildren, liveNode(fmt.Sprintf("queue.outcome.%d", i), pluginapi.UINodeRow, pluginapi.UIContainerProps{
				PaddingH:    6,
				PaddingV:    2,
				Surface:     "paper",
				BorderSides: [4]int{0, 0, 1, 3},
				BorderToken: badgeTone,
				NoFillWidth: true,
			}, liveNode(fmt.Sprintf("queue.outcome_txt.%d", i), pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       badgeText,
				FontSize:   10,
				FontWeight: 700,
				SingleLine: true,
			})))
		}
		rowChildren = append(rowChildren,
			liveNode(fmt.Sprintf("queue.rm.%d", i), pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("action.remove"),
				Icon:     "close",
				IconOnly: true,
				Variant:  "ghost",
				Width:    32,
				Height:   32,
				Disabled: u.running,
				Tooltip:  u.t("action.remove"),
			}),
		)

		nodes = append(nodes, liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
			PaddingV:    4,
			PaddingH:    6,
			Gap:         6,
			Align:       "center",
			Surface:     rowSurface,
			BorderSides: borderSides,
			BorderToken: borderToken,
		}, rowChildren...))
	}

	if len(u.items) > queuePageSize {
		totalPages := (len(u.items) + queuePageSize - 1) / queuePageSize
		curPage := start/queuePageSize + 1
		nodes = append(nodes, liveNode("queue.pager", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Justify: "between",
			Align:   "center",
			Gap:     6,
		},
			liveNode("btn.queue_prev_page", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("queue.prev_page"),
				Icon:     "chevron-left",
				IconOnly: true,
				Variant:  "secondary",
				Width:    36,
				Height:   36,
				Disabled: curPage <= 1,
				Tooltip:  u.t("queue.prev_page"),
			}),
			liveNode("queue.page_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        fmt.Sprintf("Page %d / %d", curPage, totalPages),
				FontSize:    11,
				Variant:     "muted",
				TabularNums: true,
			}),
			liveNode("btn.queue_next_page", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("queue.next_page"),
				Icon:     "chevron-right",
				IconOnly: true,
				Variant:  "secondary",
				Width:    36,
				Height:   36,
				Disabled: curPage >= totalPages,
				Tooltip:  u.t("queue.next_page"),
			}),
		))
	}

	return nodes
}

func (u *LiveUI) buildCompressControlsLocked() []pluginapi.UINode {
	nodes := []pluginapi.UINode{
		liveNode("compress.presets", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 4, Wrap: true},
			liveNode("preset.web", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_web"), Variant: "ghost", Height: 28, Disabled: u.running}),
			liveNode("preset.social", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_social"), Variant: "ghost", Height: 28, Disabled: u.running}),
			liveNode("preset.email", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_email"), Variant: "ghost", Height: 28, Disabled: u.running}),
			liveNode("preset.privacy", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_privacy"), Variant: "ghost", Height: 28, Disabled: u.running}),
			liveNode("preset.archive", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_archive"), Variant: "ghost", Height: 28, Disabled: u.running}),
		),
		liveNode("compress.mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("compress.mode_label"),
			Value:    u.compressMode,
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: "convert", Label: u.t("compress.mode_convert")},
				{Value: "compress_only", Label: u.t("compress.mode_keep")},
			},
		}),
	}

	if u.compressMode != "compress_only" {
		nodes = append(nodes, liveNode("compress.format", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("compress.format"),
			Value:    string(u.targetFormat),
			Style:    "dropdown",
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: string(imgproc.FormatWebP), Label: "WebP"},
				{Value: string(imgproc.FormatAVIF), Label: "AVIF"},
				{Value: string(imgproc.FormatPNG), Label: "PNG"},
				{Value: string(imgproc.FormatJPG), Label: "JPG"},
				{Value: string(imgproc.FormatGIF), Label: "GIF"},
				{Value: string(imgproc.FormatBMP), Label: "BMP"},
				{Value: string(imgproc.FormatTIFF), Label: "TIFF"},
				{Value: string(imgproc.FormatICO), Label: "ICO"},
				{Value: string(imgproc.FormatSVG), Label: "SVG (Minify)"},
			},
		}))
	}

	advIcon := "chevron-down"
	advLabel := u.t("action.advanced_show")
	if u.compressShowAdvanced {
		advIcon = "chevron-up"
		advLabel = u.t("action.advanced_hide")
	}

	nodes = append(nodes,
		liveNode("slider.quality", pluginapi.UINodeSlider, pluginapi.UISliderProps{
			Label:       u.t("compress.quality", u.quality),
			Value:       float64(u.quality),
			Min:         10,
			Max:         100,
			Step:        1,
			ValueSuffix: "%",
			Disabled:    u.running,
		}),
		liveNode("btn.compress_adv_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    advLabel,
			Icon:     advIcon,
			Variant:  "ghost",
			Selected: u.compressShowAdvanced,
		}),
	)

	if u.compressShowAdvanced {
		nodes = append(nodes,
			liveNode("compress.maxsize", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label:    u.t("compress.max_size"),
				Value:    u.maxSizePreset,
				Style:    "dropdown",
				Disabled: u.running,
				Options: []pluginapi.SurfaceOption{
					{Value: "none", Label: "Off"},
					{Value: "500kb", Label: "500 KB"},
					{Value: "1mb", Label: "1 MB"},
					{Value: "2mb", Label: "2 MB"},
					{Value: "5mb", Label: "5 MB"},
				},
			}),
			liveNode("chk.auto_downscale", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("compress.auto_downscale"), Checked: u.autoDownscale, Disabled: u.running}),
			liveNode("chk.skip_larger", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("compress.skip_larger"), Checked: u.skipIfLarger, Disabled: u.running}),
			liveNode("chk.apply_edits", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("compress.apply_edits"), Checked: u.applyEditsToExport, Disabled: u.running}),
		)
	}
	return nodes
}

func (u *LiveUI) buildResizeCropControlsLocked() []pluginapi.UINode {
	var dimInputs []pluginapi.UINode
	switch u.resizeMode {
	case imgproc.ResizeFit, imgproc.ResizeExact:
		dimInputs = append(dimInputs,
			liveNode("resize.dims", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8},
				liveNode("resize.w_col", pluginapi.UINodeColumn, pluginapi.UIContainerProps{Gap: 4, Grow: true},
					liveNode("lbl.resize_w", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("resize.width"), FontSize: 12, FontWeight: 500}),
					liveNode("input.width", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{Placeholder: u.t("resize.width"), Value: u.resizeW, Disabled: u.running}),
				),
				liveNode("resize.h_col", pluginapi.UINodeColumn, pluginapi.UIContainerProps{Gap: 4, Grow: true},
					liveNode("lbl.resize_h", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("resize.height"), FontSize: 12, FontWeight: 500}),
					liveNode("input.height", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{Placeholder: u.t("resize.height"), Value: u.resizeH, Disabled: u.running}),
				),
			),
		)
	case imgproc.ResizePercent:
		dimInputs = append(dimInputs,
			liveNode("lbl.resize_pct", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("resize.percent"), FontSize: 12, FontWeight: 500}),
			liveNode("input.percent", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{Placeholder: u.t("resize.percent"), Value: u.resizePct, Disabled: u.running}),
		)
	}

	nodes := []pluginapi.UINode{
		liveNode("resize.mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("resize.mode"),
			Value:    string(u.resizeMode),
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: string(imgproc.ResizeNone), Label: "None"},
				{Value: string(imgproc.ResizeFit), Label: "Fit"},
				{Value: string(imgproc.ResizeExact), Label: "Exact"},
				{Value: string(imgproc.ResizePercent), Label: "Scale %"},
			},
		}),
	}
	nodes = append(nodes, dimInputs...)
	nodes = append(nodes,
		dividerNode("div.crop"),
		liveNode("crop.aspect", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("crop.aspect"),
			Value:    u.cropAspect,
			Style:    "dropdown",
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: "free", Label: "Free"},
				{Value: "1:1", Label: "1:1"},
				{Value: "4:3", Label: "4:3"},
				{Value: "16:9", Label: "16:9"},
				{Value: "3:2", Label: "3:2"},
			},
		}),
		liveNode("crop.transforms", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Wrap: true},
			liveNode("btn.rotate_cw", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("crop.rotate_cw"), Variant: "secondary", Icon: "rotate", Disabled: u.running}),
			liveNode("btn.flip_h", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("crop.flip_h"), Variant: "secondary", Disabled: u.running}),
			liveNode("btn.crop_reset", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("crop.reset"), Variant: "ghost", Disabled: u.running}),
			liveNode("btn.apply_aspect_all", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("crop.apply_all"), Variant: "ghost", Disabled: u.running || len(u.items) <= 1}),
		),
	)
	return nodes
}

func (u *LiveUI) buildStripControlsLocked() []pluginapi.UINode {
	var banner pluginapi.UINode
	var details string
	if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
		m := u.items[u.selectedIdx].Meta
		if m.HasPrivacyRisk() {
			banner = statusBox("exif.risk", "accent", u.t("exif.status_risk"))
			details = fmt.Sprintf("EXIF: %v • GPS: %v • XMP: %v • Tags: %d", m.HasEXIF, m.HasGPS, m.HasXMP, m.TagCount)
			if m.GPSLabel != "" {
				details += " • " + m.GPSLabel
			}
		} else {
			banner = statusBox("exif.clean", "success", u.t("exif.status_clean"))
			details = "EXIF/GPS/XMP: None"
		}
	}

	nodes := []pluginapi.UINode{
		liveNode("lbl.exif", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("exif.summary"), FontSize: 13, FontWeight: 700}),
	}
	if banner.ID != "" {
		nodes = append(nodes, banner)
	}
	if details != "" {
		nodes = append(nodes, liveNode("exif.details", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     details,
			Variant:  "muted",
			FontSize: 12,
		}))
	}
	advIcon := "chevron-down"
	advLabel := u.t("action.advanced_show")
	if u.stripShowAdvanced {
		advIcon = "chevron-up"
		advLabel = u.t("action.advanced_hide")
	}

	nodes = append(nodes,
		liveNode("chk.lossless", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("exif.lossless"), Checked: u.losslessStrip, Disabled: u.running}),
		liveNode("chk.overwrite", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("exif.overwrite"), Checked: u.overwrite, Disabled: u.running}),
		liveNode("btn.strip_adv_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    advLabel,
			Icon:     advIcon,
			Variant:  "ghost",
			Selected: u.stripShowAdvanced,
		}),
	)
	if u.stripShowAdvanced {
		nodes = append(nodes,
			liveNode("chk.preserve_icc", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("exif.preserve_icc"), Checked: u.preserveICC, Disabled: u.running}),
			liveNode("chk.auto_orient", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("exif.auto_orient"), Checked: u.autoOrient, Disabled: u.running}),
		)
	}
	return nodes
}

func (u *LiveUI) buildRemoveBGControlsLocked() []pluginapi.UINode {
	nodes := []pluginapi.UINode{
		liveNode("bg.mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label: u.t("bg.engine"),
			Value: string(u.bgMode),
			Style: "dropdown",
			Options: []pluginapi.SurfaceOption{
				{Value: string(imgproc.BGRemoveCornerFlood), Label: u.t("bg.engine_flood")},
				{Value: string(imgproc.BGRemovePaperLuminance), Label: u.t("bg.engine_paper")},
				{Value: string(imgproc.BGRemoveColorKey), Label: u.t("bg.engine_key")},
				{Value: string(imgproc.BGRemoveAISubject), Label: u.t("bg.engine_ai")},
			},
		}),
	}

	if u.bgMode == imgproc.BGRemoveAISubject {
		if !u.aiModelReady {
			descKey := "bg.ai_missing_desc"
			switch {
			case u.aiModelFound && !u.aiRuntimeFound:
				descKey = "bg.ai_missing_runtime_desc"
			case !u.aiModelFound && u.aiRuntimeFound:
				descKey = "bg.ai_missing_model_desc"
			}
			actionNodes := []pluginapi.UINode{
				liveNode("btn.ai_download", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("bg.ai_download"),
					Variant:  "primary",
					Disabled: u.downloadingAI,
				}),
				liveNode("btn.ai_locate", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("bg.ai_locate"),
					Variant: "secondary",
					PickFile: &pluginapi.UIFilePickerProps{
						Label:      u.t("bg.ai_locate"),
						Mode:       "open",
						Extensions: []string{"onnx"},
					},
				}),
			}
			if !u.aiRuntimeFound {
				actionNodes = append(actionNodes, liveNode("btn.ai_locate_runtime", pluginapi.UINodeButton, pluginapi.UIButtonProps{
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
				statusBox("bg.ai_banner", "accent", u.t("bg.ai_missing_title")+": "+u.t(descKey)),
				liveNode("bg.ai_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8, Wrap: true}, actionNodes...),
			)
		} else {
			nodes = append(nodes, statusBox("bg.ai_ok", "success", u.t("bg.ai_ready")))
		}
	} else {
		nodes = append(nodes,
			liveNode("slider.tolerance", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label: u.t("bg.tolerance", u.bgTolerance),
				Value: float64(u.bgTolerance),
				Min:   1,
				Max:   100,
				Step:  1,
			}),
		)
	}

	if u.bgMode == imgproc.BGRemoveColorKey {
		nodes = append(nodes,
			liveNode("lbl.bg_key_hex", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("bg.key_hex"),
				FontSize:   12,
				FontWeight: 500,
			}),
			liveNode("bg.key_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Align: "center", Wrap: true},
				liveNode("bg.key_hex", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       u.bgKeyHex,
					Placeholder: "#FFFFFF",
					Grow:        true,
					Disabled:    u.running,
				}),
				liveNode("btn.bg_eyedropper", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("edit.eyedropper"),
					Icon:     "droplet",
					Variant:  "secondary",
					Selected: u.bgKeyEyedropper,
					Disabled: u.running,
				}),
			),
			liveNode("bg.key_swatches", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 4, Wrap: true},
				liveNode("bg.key_swatch.ffffff", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "White", Variant: "ghost", Selected: strings.EqualFold(u.bgKeyHex, "#FFFFFF"), Height: 28}),
				liveNode("bg.key_swatch.000000", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Black", Variant: "ghost", Selected: strings.EqualFold(u.bgKeyHex, "#000000"), Height: 28}),
				liveNode("bg.key_swatch.00ff00", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Green", Variant: "ghost", Selected: strings.EqualFold(u.bgKeyHex, "#00FF00"), Height: 28}),
				liveNode("bg.key_swatch.0000ff", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Blue", Variant: "ghost", Selected: strings.EqualFold(u.bgKeyHex, "#0000FF"), Height: 28}),
			),
		)
	}
	if u.bgColorErr != "" {
		nodes = append(nodes, statusBox("bg.color_err", "danger", u.t("status.error", u.bgColorErr)))
	}

	nodes = append(nodes,
		liveNode("bg.fill", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("bg.fill"),
			Value:    u.bgFill,
			Style:    "dropdown",
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: "transparent", Label: u.t("bg.fill_transparent")},
				{Value: "white", Label: u.t("bg.fill_white")},
				{Value: "sage", Label: u.t("bg.fill_sage")},
				{Value: "solid", Label: u.t("bg.fill_solid")},
				{Value: "gradient", Label: u.t("bg.fill_gradient")},
				{Value: "image", Label: u.t("bg.fill_image")},
			},
		}),
	)

	switch u.bgFill {
	case "solid", "gradient":
		nodes = append(nodes,
			liveNode("lbl.bg_color_hex", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("bg.color_hex"),
				FontSize:   12,
				FontWeight: 500,
			}),
			liveNode("bg.color_hex", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Value:       u.bgColorHex,
				Placeholder: "#E4EBE2",
				Disabled:    u.running,
			}),
			liveNode("bg.fill_swatches", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 4, Wrap: true},
				liveNode("bg.swatch.ffffff", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "White", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#FFFFFF"), Height: 28}),
				liveNode("bg.swatch.e4ebe2", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Sage", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#E4EBE2"), Height: 28}),
				liveNode("bg.swatch.1f2822", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Ink", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#1F2822"), Height: 28}),
				liveNode("bg.swatch.0ea5e9", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Blue", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#0EA5E9"), Height: 28}),
				liveNode("bg.swatch.d93829", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Red", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#D93829"), Height: 28}),
			),
		)
		if u.bgFill == "gradient" {
			nodes = append(nodes,
				liveNode("lbl.bg_grad_hex2", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("bg.grad_hex2"),
					FontSize:   12,
					FontWeight: 500,
				}),
				liveNode("bg.grad_hex2", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       u.bgGradHex2,
					Placeholder: "#6B8064",
					Disabled:    u.running,
				}),
				liveNode("lbl.bg_grad_angle", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("bg.grad_angle"),
					FontSize:   12,
					FontWeight: 500,
				}),
				liveNode("bg.grad_angle", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       strconv.Itoa(u.bgGradAngle),
					Placeholder: "135",
					Disabled:    u.running,
				}),
			)
		}
	case "image":
		label := u.t("bg.pick_image")
		if u.bgImagePath != "" {
			label = safeUIText(filepath.Base(u.bgImagePath), 120)
		}
		nodes = append(nodes,
			liveNode("bg.image_pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    label,
				Icon:     "plus",
				Disabled: u.running,
				PickFile: &pluginapi.UIFilePickerProps{
					Label:      u.t("bg.pick_image"),
					Mode:       "open",
					Extensions: imageExtensions,
				},
			}),
			liveNode("slider.bg_blur", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("bg.image_blur", u.bgImageBlur),
				Value:       float64(u.bgImageBlur),
				Min:         0,
				Max:         40,
				Step:        1,
				ValueSuffix: " px",
				Disabled:    u.running,
			}),
		)
	}

	bgAdvIcon := "chevron-down"
	bgAdvLabel := u.t("action.advanced_show")
	if u.bgShowAdvanced {
		bgAdvIcon = "chevron-up"
		bgAdvLabel = u.t("action.advanced_hide")
	}

	nodes = append(nodes,
		liveNode("btn.bg_adv_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    bgAdvLabel,
			Icon:     bgAdvIcon,
			Variant:  "ghost",
			Selected: u.bgShowAdvanced,
		}),
	)

	if u.bgShowAdvanced {
		nodes = append(nodes,
			liveNode("slider.feather", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("bg.feather", u.bgFeather),
				Value:       float64(u.bgFeather),
				Min:         0,
				Max:         30,
				Step:        1,
				ValueSuffix: " px",
				Disabled:    u.running,
			}),
			liveNode("bg.decontaminate", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
				Label:    u.t("bg.decontaminate"),
				Checked:  u.bgDecontaminate,
				Disabled: u.running,
			}),
			liveNode("bg.edge_shift", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("bg.edge_shift", u.bgEdgeShift),
				Value:       float64(u.bgEdgeShift),
				Min:         -4,
				Max:         4,
				Step:        1,
				ValueSuffix: " px",
				Disabled:    u.running,
			}),
			liveNode("btn.ai_models_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("bg.ai_models_title"),
				Variant:  "ghost",
				Selected: u.showModelManager,
			}),
		)
		if u.showModelManager {
			installed := imgproc.ListInstalledAIModels(u.sharedToolsDir, u.dataDir, u.customModelPath, u.customInpaintModelPath, u.customRTPath)
			if len(installed) == 0 {
				nodes = append(nodes, liveNode("ai.models_empty", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:     u.t("bg.ai_models_empty"),
					Variant:  "muted",
					FontSize: 12,
				}))
			} else {
				for idx, m := range installed {
					nodes = append(nodes, liveNode(fmt.Sprintf("ai.model_row.%d", idx), pluginapi.UINodeRow, pluginapi.UIContainerProps{
						Gap:         6,
						Align:       "center",
						PaddingV:    4,
						PaddingH:    6,
						Surface:     "paper",
						BorderSides: [4]int{0, 0, 1, 0},
						BorderToken: "quiet",
					},
						liveNode(fmt.Sprintf("ai.model_lbl.%d", idx), pluginapi.UINodeText, pluginapi.UITextProps{
							Text:        safeUIText(fmt.Sprintf("%s • %s", m.Name, humanBytes(m.SizeBytes)), 120),
							FontSize:    12,
							Grow:        true,
							SingleLine:  true,
							TabularNums: true,
						}),
						liveNode(fmt.Sprintf("ai.model_del.%d", idx), pluginapi.UINodeButton, pluginapi.UIButtonProps{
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
			}
		}
	}
	return nodes
}

func statusBox(id, tone, msg string) pluginapi.UINode {
	return liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Surface:     "paper",
		Padding:     10,
		BorderSides: [4]int{0, 0, 2, 4},
		BorderToken: tone,
	},
		liveNode(id+".msg", pluginapi.UINodeText, pluginapi.UITextProps{
			Text: msg,
		}),
	)
}

func cropAspectRatio(aspect string) (bool, float64) {
	switch aspect {
	case "1:1":
		return true, 1.0
	case "4:3":
		return true, 4.0 / 3.0
	case "16:9":
		return true, 16.0 / 9.0
	case "3:2":
		return true, 3.0 / 2.0
	default:
		return false, 0
	}
}

func dividerNode(id string) pluginapi.UINode {
	return liveNode(id, pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Height:  2,
		Surface: "ground",
	})
}

func (u *LiveUI) buildCheckerOps(w, h float64) []pluginapi.UICanvasOp {
	ops := []pluginapi.UICanvasOp{
		{Kind: "rect", X: 0, Y: 0, W: w, H: h, Token: "paper"},
	}
	if w <= 0 || h <= 0 {
		return ops
	}
	// Keep checkerboard op count bounded (<= ~160 rects/canvas) at all zoom levels.
	cell := max(16.0, math.Ceil(math.Sqrt((w*h)/240.0)))
	for y := 0.0; y < h; y += cell {
		row := int(y / cell)
		for x := 0.0; x < w; x += cell {
			col := int(x / cell)
			if (row+col)%2 == 1 {
				ops = append(ops, pluginapi.UICanvasOp{
					Kind:  "rect",
					X:     x,
					Y:     y,
					W:     min(cell, w-x),
					H:     min(cell, h-y),
					Token: "ground",
				})
			}
			if len(ops) >= 200 {
				return ops
			}
		}
	}
	return ops
}

func buildCropStaticOps(cx, cy, cw, ch float64) []pluginapi.UICanvasOp {
	ops := []pluginapi.UICanvasOp{
		{Kind: "rect", X: cx, Y: cy, W: cw, H: 2, Token: "accent"},
		{Kind: "rect", X: cx, Y: cy + ch - 2, W: cw, H: 2, Token: "accent"},
		{Kind: "rect", X: cx, Y: cy, W: 2, H: ch, Token: "accent"},
		{Kind: "rect", X: cx + cw - 2, Y: cy, W: 2, H: ch, Token: "accent"},
	}
	return append(ops, buildCropDimOps(cx, cy, cw, ch)...)
}

func buildCropDimOps(cx, cy, cw, ch float64) []pluginapi.UICanvasOp {
	return []pluginapi.UICanvasOp{
		// Rule-of-thirds vertical lines (rendered as 1px rect because host "line" op is horizontal)
		{Kind: "rect", X: cx + cw/3, Y: cy, W: 1, H: ch, Token: "paper"},
		{Kind: "rect", X: cx + 2*cw/3, Y: cy, W: 1, H: ch, Token: "paper"},
		// Rule-of-thirds horizontal lines
		{Kind: "rect", X: cx, Y: cy + ch/3, W: cw, H: 1, Token: "paper"},
		{Kind: "rect", X: cx, Y: cy + 2*ch/3, W: cw, H: 1, Token: "paper"},
	}
}

func humanBytes(b int64) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	kb := float64(b) / 1024
	if kb < 1024 {
		return fmt.Sprintf("%.1f KB", kb)
	}
	return fmt.Sprintf("%.2f MB", kb/1024)
}
