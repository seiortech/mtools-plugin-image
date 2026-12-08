package imgui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) Event(ctx context.Context, event pluginapi.UIEvent, session *pluginapi.UISession) error {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return nil
	}
	if session != nil {
		u.lastSession = session
	}
	u.errorMsg = ""
	shouldRender := true
	var previewDelay time.Duration = -1 // < 0 means no background preview needed
	var toRemoveAssets []string
	var assetsDir string
	if session != nil {
		assetsDir = session.AssetsDir()
	}

	switch event.Node {
	case "root":
		if event.Kind == pluginapi.UIEventView {
			var w, h int
			if _, err := fmt.Sscanf(strings.TrimSpace(event.Value), "%dx%d", &w, &h); err == nil && w > 0 && h > 0 {
				u.viewportW = float64(w)
				u.viewportH = float64(h)
				if !u.viewportFromScroll {
					if u.viewportW < 720 {
						u.stageW = max(280, u.viewportW-32)
					} else {
						railW := float64(u.railWidth)
						if u.railCollapsed {
							railW = 48
						}
						u.stageW = max(320, u.viewportW-railW-48)
					}
					u.stageH = max(320, u.viewportH-120)
				}
				if !u.fsViewportFromScroll {
					u.fsStageW = max(480, u.viewportW-32)
					u.fsStageH = max(400, u.viewportH-80)
				}
				if u.viewportW < 1050 && u.compareMode == "split" {
					u.compareMode = "single"
				}
				u.recalcPreviewDisplayBoundsLocked()
			} else {
				shouldRender = false
			}
		} else {
			shouldRender = false
		}

	case "settings":
		if event.Kind == pluginapi.UIEventChange {
			u.reloadSettingsFromDiskLocked(session)
			if len(u.items) > 0 {
				u.syncSelectedPreviewFromCacheLocked()
				previewDelay = 15 * time.Millisecond
			}
		} else {
			shouldRender = false
		}

	case "root.col":
		if event.Kind == pluginapi.UIEventShortcut {
			switch event.Value {
			case "Cmd+Z", "Ctrl+Z":
				if u.activeTab == "edit" {
					_, shouldRender, previewDelay = u.handleEditEventLocked(pluginapi.UIEvent{Node: "btn.edit_undo", Kind: pluginapi.UIEventClick}, session)
				} else {
					shouldRender = false
				}
			case "Cmd+Shift+Z", "Ctrl+Shift+Z", "Ctrl+Y":
				if u.activeTab == "edit" {
					_, shouldRender, previewDelay = u.handleEditEventLocked(pluginapi.UIEvent{Node: "btn.edit_redo", Kind: pluginapi.UIEventClick}, session)
				} else {
					shouldRender = false
				}
			case "[":
				if u.activeTab == "edit" {
					u.editBrushSize = max(4, u.editBrushSize-8)
				} else {
					shouldRender = false
				}
			case "]":
				if u.activeTab == "edit" {
					u.editBrushSize = min(120, u.editBrushSize+8)
				} else {
					shouldRender = false
				}
			case "Enter":
				if u.activeTab == "edit" && u.editTool == "eraser" && len(u.pendingMaskStrokes) > 0 {
					_, shouldRender, previewDelay = u.handleEditEventLocked(pluginapi.UIEvent{Node: "btn.edit_erase_apply", Kind: pluginapi.UIEventClick}, session)
				} else {
					shouldRender = false
				}
			case "c", "C":
				if u.activeTab == "edit" {
					u.editCompare = !u.editCompare
				} else if u.compareMode == "single" {
					u.compareMode = "split"
				} else {
					u.compareMode = "single"
				}
				u.recalcPreviewDisplayBoundsLocked()
			case "ArrowLeft", "Alt+ArrowLeft":
				if u.stepSelectedLocked(-1) {
					u.scheduleThumbsLocked(session)
					previewDelay = 15 * time.Millisecond
				}
			case "ArrowRight", "Alt+ArrowRight":
				if u.stepSelectedLocked(1) {
					u.scheduleThumbsLocked(session)
					previewDelay = 15 * time.Millisecond
				}
			case "=", "+", "Cmd+=", "Ctrl+=":
				u.setPreviewZoomLocked(u.previewZoom * 1.2)
			case "-", "Cmd+-", "Ctrl+-":
				u.setPreviewZoomLocked(u.previewZoom / 1.2)
			case "0", "Cmd+0", "Ctrl+0":
				u.setPreviewZoomLocked(1.0)
			case "f", "F":
				if len(u.items) > 0 {
					if u.fullscreenOpen {
						u.fullscreenOpen = false
					} else {
						u.openFullscreenLocked("both")
					}
				}
			case "Escape":
				switch {
				case u.detectModalOpen:
					u.detectModalOpen = false
					u.detectCandidates = nil
					u.detectSelectedIdx = 0
				case u.localWarnOpen:
					u.localWarnOpen = false
					u.localWarnPendingAction = ""
				case u.profilesModalOpen:
					u.profilesModalOpen = false
					u.profileFormErr = ""
				case u.fullscreenOpen:
					u.fullscreenOpen = false
				case u.editEyedropper || u.bgKeyEyedropper:
					u.editEyedropper = false
					u.bgKeyEyedropper = false
				case u.editClonePicking:
					u.editClonePicking = false
				case len(u.pendingMaskStrokes) > 0:
					u.pendingMaskStrokes = nil
					u.pendingPromptMaskStrokes = nil
					u.promptErr = ""
				default:
					u.statusMsg = ""
					u.errorMsg = ""
				}
			default:
				shouldRender = false
			}
		} else {
			shouldRender = false
		}

	case "main.split":
		if event.Kind == pluginapi.UIEventResize {
			if w, err := strconv.Atoi(strings.TrimSpace(event.Value)); err == nil && w >= 280 && w <= 480 {
				u.railWidth = float32(w)
				if !u.viewportFromScroll && u.viewportW > 0 {
					u.stageW = max(360, u.viewportW-float64(w)-48)
					u.recalcPreviewDisplayBoundsLocked()
					shouldRender = true
					break
				}
			}
		}
		shouldRender = false

	case "btn.rail_toggle", "btn.rail_expand":
		u.railCollapsed = !u.railCollapsed
		if !u.viewportFromScroll && u.viewportW > 0 {
			railW := float64(u.railWidth)
			if u.railCollapsed {
				railW = 48
			}
			u.stageW = max(360, u.viewportW-railW-48)
			u.recalcPreviewDisplayBoundsLocked()
		}

	case "btn.local_reqs_toggle":
		u.localReqsExpanded = !u.localReqsExpanded

	case "tab.mode":
		switch event.Value {
		case "compress", "resize_crop", "strip_exif", "remove_bg", "edit":
			u.activeTab = event.Value
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}

	case "btn.cancel_download":
		if u.downloadCancel != nil {
			u.downloadCancel()
		}
		if u.inpaintDownloadCancel != nil {
			u.inpaintDownloadCancel()
		}

	case "btn.history_toggle":
		u.historyOpen = !u.historyOpen
		if u.historyOpen {
			u.railCollapsed = false
			if u.history != nil {
				u.historyItems = u.history.All()
			}
		}
	case "img.hist_clear":
		if u.history != nil {
			if err := u.history.ClearAll(); err != nil && session != nil {
				session.Logger().Warn("failed to clear history", "component", "liveui", "err", pluginapi.RedactString(err.Error()))
			}
			u.historyItems = u.history.All()
			u.statusMsg = u.t("history.cleared")
		}
	case "btn.prompt_detect_sdcli", "btn.profiles_detect_sdcli":
		u.startSDCLIDetectLocked(session)
	case "img.detect_select":
		if event.Kind == pluginapi.UIEventSelect {
			if idx, err := strconv.Atoi(strings.TrimSpace(event.Value)); err == nil && idx >= 0 && idx < len(u.detectCandidates) {
				u.detectSelectedIdx = idx
			}
		} else {
			shouldRender = false
		}
	case "img.detect_apply":
		if u.detectModalOpen && len(u.detectCandidates) > 0 {
			idx := u.detectSelectedIdx
			if idx < 0 || idx >= len(u.detectCandidates) {
				idx = 0
			}
			chosen := u.detectCandidates[idx]
			u.detectModalOpen = false
			u.detectCandidates = nil
			u.detectSelectedIdx = 0
			u.applyDetectedSDCLILocked(chosen, session)
		} else {
			shouldRender = false
		}
	case "img.detect_cancel", "img.detect_dialog":
		if event.Node == "img.detect_cancel" || event.Kind == pluginapi.UIEventClose {
			u.detectModalOpen = false
			u.detectCandidates = nil
			u.detectSelectedIdx = 0
		} else {
			shouldRender = false
		}
	default:
		if strings.HasPrefix(event.Node, "img.hist_del_") {
			safeID := strings.TrimPrefix(event.Node, "img.hist_del_")
			if u.history != nil {
				if entryID := resolveHistoryEntryID(u.historyItems, safeID); entryID != "" {
					if err := u.history.Delete(entryID); err != nil && session != nil {
						session.Logger().Warn("failed to delete history item", "component", "liveui", "err", pluginapi.RedactString(err.Error()))
					}
					u.historyItems = u.history.All()
					u.statusMsg = u.t("history.removed")
					break
				}
			}
			shouldRender = false
			break
		}
		out := u.dispatchFeatureEventLocked(event, session)
		if out.alreadyHandled {
			return nil
		}
		if out.handled {
			shouldRender = out.shouldRender
			previewDelay = out.previewDelay
			if out.scheduleThumbs {
				u.scheduleThumbsLocked(session)
			}
			toRemoveAssets = append(toRemoveAssets, out.removeAssets...)
		} else if handled, editRender, editPreviewDelay := u.handleEditEventLocked(event, session); handled {
			shouldRender = editRender
			previewDelay = editPreviewDelay
		} else {
			shouldRender = false
		}
	}

	if previewDelay >= 0 && len(u.items) > 0 {
		u.schedulePreviewLocked(previewDelay, session)
	}
	u.mu.Unlock()

	removeAssetFiles(assetsDir, toRemoveAssets)

	if !shouldRender {
		return nil
	}
	return u.renderSession(session)
}

func (u *LiveUI) dispatchFeatureEventLocked(event pluginapi.UIEvent, session *pluginapi.UISession) eventOutcome {
	if out := u.handlePreviewEventLocked(event, session); out.handled {
		return out
	}
	if out := u.handleQueueEventLocked(event, session); out.handled {
		return out
	}
	if out := u.handleCompressEventLocked(event); out.handled {
		return out
	}
	if out := u.handleResizeCropEventLocked(event); out.handled {
		return out
	}
	if out := u.handleStripExifEventLocked(event); out.handled {
		return out
	}
	if out := u.handleRemoveBGEventLocked(event, session); out.handled {
		return out
	}
	if out := u.handleBatchEventLocked(event, session); out.handled {
		return out
	}
	return eventOutcome{}
}

func (u *LiveUI) renderSession(session *pluginapi.UISession) error {
	u.renderMu.Lock()
	defer u.renderMu.Unlock()
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return nil
	}
	u.rev++
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if session != nil {
		if err := session.Render(tree); err != nil {
			session.Logger().Error("live ui render failed", "component", "liveui", "rev", tree.Rev, "error", pluginapi.RedactString(err.Error()))
			return err
		}
	}
	return nil
}

func (u *LiveUI) renderThrottled(session *pluginapi.UISession, force bool) {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return
	}
	now := time.Now()
	if !force && !u.lastProgressRender.IsZero() && now.Sub(u.lastProgressRender) < progressRenderInterval {
		u.mu.Unlock()
		return
	}
	u.lastProgressRender = now
	u.mu.Unlock()
	_ = u.renderSession(session)
}
