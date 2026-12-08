package imgui

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"unicode/utf8"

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
	if u.detectModalOpen && len(u.detectCandidates) > 0 {
		rootChildren = append(rootChildren, u.buildDetectBinaryDialogLocked())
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
		if !u.running {
			if safeOut, ok := pluginapi.SafeShellPath(u.lastOutPath); ok {
				rightControls = append(rightControls,
					liveNode("btn.reveal", pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:       u.t("action.reveal"),
						Variant:     "ghost",
						ShellAction: pluginapi.ShellActionReveal,
						ShellPath:   safeOut,
					}),
				)
			}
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
	histVariant := "secondary"
	if u.historyOpen {
		histVariant = "primary"
	}
	rightControls = append(rightControls,
		liveNode("btn.history_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   fmt.Sprintf("%s (%d)", u.t("history.tab"), len(u.historyItems)),
			Variant: histVariant,
			Height:  36,
		}),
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

	if u.historyOpen {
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
			}, u.buildHistoryPanelLocked()),
		)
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
		if safeOut, ok := pluginapi.SafeShellPath(u.lastOutPath); ok {
			footerActions = append(footerActions, liveNode("btn.reveal", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:       u.t("action.reveal"),
				Variant:     "secondary",
				ShellAction: pluginapi.ShellActionReveal,
				ShellPath:   safeOut,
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
			func() pluginapi.UINode {
				if safeDir, ok := pluginapi.SafeShellPath(u.outDir); ok && !(u.overwrite && u.activeTab == "strip_exif") {
					footerActions = append(footerActions, liveNode("btn.open_outdir", pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:       u.t("action.open_folder"),
						Variant:     "secondary",
						ShellAction: pluginapi.ShellActionOpenFolder,
						ShellPath:   safeDir,
					}))
				}
				return liveNode("rail.footer_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{
					Gap:   8,
					Align: "center",
					Wrap:  true,
				}, footerActions...)
			}(),
		),
	)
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

func (u *LiveUI) buildHistoryPanelLocked() pluginapi.UINode {
	items := make([]pluginapi.UIHistoryItem, 0, len(u.historyItems))
	for _, e := range u.historyItems {
		revealPath := e.OutputFile
		if revealPath == "" && len(e.Outputs) > 0 {
			revealPath = e.Outputs[0]
		}
		if revealPath == "" {
			revealPath = e.OutputDir
		}
		title := e.Title
		if title == "" {
			title = filepath.Base(revealPath)
		}
		if title == "" || title == "." {
			title = e.Operation
		}
		items = append(items, pluginapi.UIHistoryItem{
			ID:         e.ID,
			Title:      title,
			Subtitle:   e.Summary,
			Timestamp:  e.CompletedAt.Local().Format("2006-01-02 15:04"),
			RevealPath: revealPath,
			CanDelete:  true,
		})
	}
	return pluginapi.BuildHistorySection(pluginapi.UIHistorySectionProps{
		IDPrefix:    "img.hist",
		Title:       u.t("history.title"),
		EmptyTitle:  u.t("history.empty_title"),
		EmptyBody:   u.t("history.empty_body"),
		ShowLabel:   u.t("history.show"),
		ClearLabel:  u.t("history.clear_all"),
		DeleteLabel: "×",
		Items:       items,
	})
}

func (u *LiveUI) buildDetectBinaryDialogLocked() pluginapi.UINode {
	opts := make([]pluginapi.BinaryPickerOption, 0, len(u.detectCandidates))
	for _, c := range u.detectCandidates {
		src := c.Source.Label()
		lbl := "sd-cli — " + src
		if c.Version != "" {
			lbl = fmt.Sprintf("sd-cli %s — %s", c.Version, src)
		}
		opts = append(opts, pluginapi.BinaryPickerOption{
			Label:   lbl,
			Path:    c.Path,
			Source:  src,
			Version: c.Version,
		})
	}
	return pluginapi.BuildBinaryPickerDialog(pluginapi.BinaryPickerDialogProps{
		DialogID:    "img.detect_dialog",
		SelectID:    "img.detect_select",
		CancelID:    "img.detect_cancel",
		ApplyID:     "img.detect_apply",
		Title:       u.t("detect.modal_title"),
		Subtitle:    u.t("detect.modal_subtitle"),
		SelectLabel: u.t("detect.select_label"),
		PathLabel:   u.t("detect.path_label"),
		CancelLabel: u.t("detect.cancel"),
		ApplyLabel:  u.t("detect.apply"),
		Open:        u.detectModalOpen,
		SelectedIdx: u.detectSelectedIdx,
		Options:     opts,
	})
}
