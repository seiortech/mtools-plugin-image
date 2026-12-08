package imgui

import (
	"fmt"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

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
		if oc, ok := u.itemOutcomes[imgproc.CaseFoldPath(it.Path)]; ok {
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
			if oc.Status == "done" {
				if safeOut, ok := pluginapi.SafeShellPath(oc.OutputPath); ok {
					rowChildren = append(rowChildren, liveNode(fmt.Sprintf("q.reveal.%d", i), pluginapi.UINodeButton, pluginapi.UIButtonProps{
						Label:       u.t("history.show"),
						Variant:     "ghost",
						Height:      28,
						ShellAction: pluginapi.ShellActionReveal,
						ShellPath:   safeOut,
					}))
				}
			}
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
