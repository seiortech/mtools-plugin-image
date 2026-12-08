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

func (u *LiveUI) handlePreviewEventLocked(event pluginapi.UIEvent, session *pluginapi.UISession) eventOutcome {
	switch event.Node {
	case "btn.fullscreen_both":
		u.openFullscreenLocked("both")
		return handledOutcome(true, -1)
	case "btn.fullscreen_after":
		u.openFullscreenLocked("after")
		return handledOutcome(true, -1)
	case "btn.fullscreen_before":
		u.openFullscreenLocked("before")
		return handledOutcome(true, -1)
	case "preview.after.canvas":
		if event.Kind == pluginapi.UIEventClick {
			u.openFullscreenLocked("after")
			return handledOutcome(true, -1)
		}
		return handledOutcome(false, -1)
	case "preview.before.canvas":
		if u.bgKeyEyedropper && u.activeTab == "remove_bg" && event.Kind == pluginapi.UIEventClick {
			pts := parseCanvasPoints(event.Value, max(u.beforeW, 1), max(u.beforeH, 1))
			if len(pts) > 0 {
				if hex, ok2 := u.sampleOriginalColorAtLocked(pts[0].X, pts[0].Y); ok2 {
					u.bgKeyHex = hex
					u.bgColorErr = ""
					u.bgKeyEyedropper = false
					return handledOutcome(true, 15*time.Millisecond)
				}
			}
			u.bgKeyEyedropper = false
			return handledOutcome(true, -1)
		}
		if event.Kind == pluginapi.UIEventClick && u.activeTab != "resize_crop" {
			u.openFullscreenLocked("before")
			return handledOutcome(true, -1)
		}
		return handledOutcome(false, -1)
	case "fullscreen.dialog":
		if event.Kind == pluginapi.UIEventClose {
			u.fullscreenOpen = false
			return handledOutcome(true, -1)
		}
		return handledOutcome(false, -1)
	case "fullscreen.controls":
		if event.Kind == pluginapi.UIEventShortcut {
			switch event.Value {
			case "ArrowLeft":
				if u.stepSelectedLocked(-1) {
					return eventOutcome{
						handled:        true,
						shouldRender:   true,
						previewDelay:   15 * time.Millisecond,
						scheduleThumbs: true,
					}
				}
				return handledOutcome(true, -1)
			case "ArrowRight":
				if u.stepSelectedLocked(1) {
					return eventOutcome{
						handled:        true,
						shouldRender:   true,
						previewDelay:   15 * time.Millisecond,
						scheduleThumbs: true,
					}
				}
				return handledOutcome(true, -1)
			case "=", "+":
				u.setFullscreenZoomLocked(u.fullscreenZoom * 1.2)
				return handledOutcome(true, -1)
			case "-":
				u.setFullscreenZoomLocked(u.fullscreenZoom / 1.2)
				return handledOutcome(true, -1)
			case "0":
				u.setFullscreenZoomLocked(1.0)
				return handledOutcome(true, -1)
			case "1":
				u.setFullscreenModeLocked("both")
				return handledOutcome(true, -1)
			case "2":
				u.setFullscreenModeLocked("after")
				return handledOutcome(true, -1)
			case "3":
				u.setFullscreenModeLocked("before")
				return handledOutcome(true, -1)
			case "f", "F", "Escape":
				u.fullscreenOpen = false
				return handledOutcome(true, -1)
			default:
				return handledOutcome(false, -1)
			}
		}
		return handledOutcome(false, -1)
	case "btn.fs_mode_both":
		u.setFullscreenModeLocked("both")
		return handledOutcome(true, -1)
	case "btn.fs_mode_after":
		u.setFullscreenModeLocked("after")
		return handledOutcome(true, -1)
	case "btn.fs_mode_before":
		u.setFullscreenModeLocked("before")
		return handledOutcome(true, -1)
	case "btn.fs_prev_image":
		if u.stepSelectedLocked(-1) {
			return eventOutcome{
				handled:        true,
				shouldRender:   true,
				previewDelay:   15 * time.Millisecond,
				scheduleThumbs: true,
			}
		}
		return handledOutcome(true, -1)
	case "btn.fs_next_image":
		if u.stepSelectedLocked(1) {
			return eventOutcome{
				handled:        true,
				shouldRender:   true,
				previewDelay:   15 * time.Millisecond,
				scheduleThumbs: true,
			}
		}
		return handledOutcome(true, -1)
	case "btn.fs_zoom_in":
		u.setFullscreenZoomLocked(u.fullscreenZoom * 1.2)
		return handledOutcome(true, -1)
	case "btn.fs_zoom_out":
		u.setFullscreenZoomLocked(u.fullscreenZoom / 1.2)
		return handledOutcome(true, -1)
	case "btn.fs_zoom_fit":
		u.setFullscreenZoomLocked(1.0)
		return handledOutcome(true, -1)
	case "fullscreen.scroll":
		switch event.Kind {
		case pluginapi.UIEventScroll:
			return handledOutcome(u.handleFullscreenScrollLocked(event.Value), -1)
		case pluginapi.UIEventZoom:
			if factor, err := strconv.ParseFloat(strings.TrimSpace(event.Value), 64); err == nil && factor > 0 {
				u.setFullscreenZoomLocked(u.fullscreenZoom * factor)
				return handledOutcome(true, -1)
			}
			return handledOutcome(false, -1)
		default:
			return handledOutcome(false, -1)
		}
	case "stage.scroll":
		switch event.Kind {
		case pluginapi.UIEventScroll:
			return handledOutcome(u.handleStageScrollLocked(event.Value), -1)
		case pluginapi.UIEventZoom:
			if factor, err := strconv.ParseFloat(strings.TrimSpace(event.Value), 64); err == nil && factor > 0 {
				u.setPreviewZoomLocked(u.previewZoom * factor)
				return handledOutcome(true, -1)
			}
			return handledOutcome(false, -1)
		default:
			return handledOutcome(false, -1)
		}
	case "btn.zoom_in":
		u.setPreviewZoomLocked(u.previewZoom * 1.2)
		return handledOutcome(true, -1)
	case "btn.zoom_out":
		u.setPreviewZoomLocked(u.previewZoom / 1.2)
		return handledOutcome(true, -1)
	case "btn.zoom_fit":
		u.setPreviewZoomLocked(1.0)
		return handledOutcome(true, -1)
	case "btn.compare_toggle":
		if u.compareMode == "single" {
			u.compareMode = "split"
		} else {
			u.compareMode = "single"
		}
		u.recalcPreviewDisplayBoundsLocked()
		return handledOutcome(true, -1)
	case "btn.peek_original":
		u.peekOriginal = !u.peekOriginal
		return handledOutcome(true, -1)
	}
	_ = session
	return eventOutcome{}
}

func (u *LiveUI) handleStageScrollLocked(val string) bool {
	parts := strings.Split(val, ",")
	if len(parts) < 4 {
		return false
	}
	cw, errW := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	ch, errH := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
	if errW != nil || errH != nil || cw <= 0 || ch <= 0 {
		return false
	}
	if u.viewportFromScroll && math.Abs(cw-u.stageW) < 8 && math.Abs(ch-u.stageH) < 8 {
		return false
	}
	u.stageW = cw
	u.stageH = ch
	u.viewportFromScroll = true
	u.recalcPreviewDisplayBoundsLocked()
	return true
}

func (u *LiveUI) setPreviewZoomLocked(z float64) {
	u.previewZoom = clampFloat(z, minPreviewZoom, maxPreviewZoom)
	u.recalcPreviewDisplayBoundsLocked()
}

func (u *LiveUI) openFullscreenLocked(mode string) {
	if len(u.items) == 0 {
		return
	}
	switch mode {
	case "after", "before", "both":
		u.fullscreenMode = mode
	default:
		u.fullscreenMode = "both"
	}
	u.fullscreenOpen = true
	u.fullscreenZoom = 1.0
	u.recalcFullscreenDisplayBoundsLocked()
}

func (u *LiveUI) setFullscreenModeLocked(mode string) {
	switch mode {
	case "after", "before", "both":
		if u.fullscreenMode == mode {
			return
		}
		u.fullscreenMode = mode
		u.recalcFullscreenDisplayBoundsLocked()
	}
}

func (u *LiveUI) setFullscreenZoomLocked(z float64) {
	u.fullscreenZoom = clampFloat(z, minPreviewZoom, maxFullscreenZoom)
	u.recalcFullscreenDisplayBoundsLocked()
}

func (u *LiveUI) handleFullscreenScrollLocked(val string) bool {
	parts := strings.Split(val, ",")
	if len(parts) < 4 {
		return false
	}
	cw, errW := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	ch, errH := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
	if errW != nil || errH != nil || cw <= 0 || ch <= 0 {
		return false
	}
	if u.fsViewportFromScroll && math.Abs(cw-u.fsStageW) < 8 && math.Abs(ch-u.fsStageH) < 8 {
		return false
	}
	u.fsStageW = cw
	u.fsStageH = ch
	u.fsViewportFromScroll = true
	u.recalcFullscreenDisplayBoundsLocked()
	return true
}

func (u *LiveUI) cancelPreviewLocked() {
	u.previewGen++
	if u.previewTimer != nil {
		u.previewTimer.Stop()
		u.previewTimer = nil
	}
	if u.previewCancel != nil {
		u.previewCancel()
		u.previewCancel = nil
	}
}

func (u *LiveUI) previewCardBoxLocked() (float64, float64) {
	sw := u.stageW
	if sw <= 0 {
		sw = defaultStageW
	}
	sh := u.stageH
	if sh <= 0 {
		sh = defaultStageH
	}
	z := u.previewZoom
	if z <= 0 {
		z = 1.0
	}
	baseW := max(220.0, (sw-32-16-56)/2.0)
	if u.activeTab == "edit" && !u.editCompare {
		baseW = max(320.0, sw-32-16-40)
	}
	baseH := max(220.0, sh-32-28-26-12-46)
	return clampFloat(baseW*z, 180, 1400), clampFloat(baseH*z, 180, 1400)
}

func orientedDimensions(item imgproc.ImageItem, autoOrient bool) (float64, float64) {
	w := float64(max(item.Width, 1))
	h := float64(max(item.Height, 1))
	if autoOrient && item.Meta.Orientation >= 5 && item.Meta.Orientation <= 8 {
		return h, w
	}
	return w, h
}

func (u *LiveUI) recalcPreviewDisplayBoundsLocked() {
	cardMaxW, cardMaxH := u.previewCardBoxLocked()
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		u.beforeW = min(cardMaxW, 360)
		u.beforeH = min(cardMaxH, 360)
		u.afterW = u.beforeW
		u.afterH = u.beforeH
		return
	}
	item := u.items[u.selectedIdx]
	var srcW, srcH float64
	if img, ok := u.previewLRU.Get(item.Path); ok && img != nil {
		b := img.Bounds()
		srcW = float64(max(b.Dx(), 1))
		srcH = float64(max(b.Dy(), 1))
	} else {
		srcW, srcH = orientedDimensions(item, u.autoOrient)
	}
	maxUpscale := 8.0 * max(u.previewZoom, 1.0)
	bw, bh := fitToBox(srcW, srcH, cardMaxW, cardMaxH, maxUpscale)
	u.beforeW = bw
	u.beforeH = bh

	switch u.activeTab {
	case "compress", "strip_exif":
		u.afterW = bw
		u.afterH = bh
	default:
		if u.afterImgW > 0 && u.afterImgH > 0 {
			u.afterW, u.afterH = fitToBox(u.afterImgW, u.afterImgH, cardMaxW, cardMaxH, maxUpscale)
		} else {
			u.afterW = bw
			u.afterH = bh
		}
	}
	if u.fullscreenOpen {
		u.recalcFullscreenDisplayBoundsLocked()
	}
}

func (u *LiveUI) fullscreenCardBoxLocked() (float64, float64) {
	sw := u.fsStageW
	if sw <= 0 {
		if u.viewportW > 0 {
			sw = max(880, u.viewportW+180)
		} else {
			sw = 1120
		}
	}
	sh := u.fsStageH
	if sh <= 0 {
		if u.viewportH > 0 {
			sh = max(520, u.viewportH-80)
		} else {
			sh = 680
		}
	}
	z := u.fullscreenZoom
	if z <= 0 {
		z = 1.0
	}
	var baseW float64
	if u.fullscreenMode == "after" || u.fullscreenMode == "before" {
		baseW = max(320.0, sw-32-28)
	} else {
		baseW = max(260.0, (sw-32-16-56)/2.0)
	}
	baseH := max(240.0, sh-32-44)
	return clampFloat(baseW*z, 220, 3200), clampFloat(baseH*z, 220, 3200)
}

func (u *LiveUI) recalcFullscreenDisplayBoundsLocked() {
	cardMaxW, cardMaxH := u.fullscreenCardBoxLocked()
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		u.fsBeforeW = min(cardMaxW, 480)
		u.fsBeforeH = min(cardMaxH, 480)
		u.fsAfterW = u.fsBeforeW
		u.fsAfterH = u.fsBeforeH
		return
	}
	item := u.items[u.selectedIdx]
	var srcW, srcH float64
	if img, ok := u.previewLRU.Get(item.Path); ok && img != nil {
		b := img.Bounds()
		srcW = float64(max(b.Dx(), 1))
		srcH = float64(max(b.Dy(), 1))
	} else {
		srcW, srcH = orientedDimensions(item, u.autoOrient)
	}
	maxUpscale := 8.0 * max(u.fullscreenZoom, 1.0)
	bw, bh := fitToBox(srcW, srcH, cardMaxW, cardMaxH, maxUpscale)
	u.fsBeforeW = bw
	u.fsBeforeH = bh

	switch u.activeTab {
	case "compress", "strip_exif":
		u.fsAfterW = bw
		u.fsAfterH = bh
	default:
		if u.afterImgW > 0 && u.afterImgH > 0 {
			u.fsAfterW, u.fsAfterH = fitToBox(u.afterImgW, u.afterImgH, cardMaxW, cardMaxH, maxUpscale)
		} else {
			u.fsAfterW = bw
			u.fsAfterH = bh
		}
	}
}

func (u *LiveUI) syncSelectedPreviewFromCacheLocked() {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		u.beforePreview = ""
		u.afterPreview = ""
		u.afterSummary = ""
		u.afterImgW = 0
		u.afterImgH = 0
		u.recalcPreviewDisplayBoundsLocked()
		return
	}
	item := u.items[u.selectedIdx]
	if asset, ok := u.beforeAssets.Get(item.Path); ok {
		u.beforePreview = asset
	} else {
		u.beforePreview = ""
	}

	switch u.activeTab {
	case "compress":
		u.afterPreview = u.beforePreview
		targetFmt := u.resolvedTargetFormatLocked(item)
		u.afterTransparent = targetFmt == imgproc.FormatPNG || targetFmt == imgproc.FormatWebP || targetFmt == imgproc.FormatAVIF
		if targetFmt == imgproc.FormatSVG {
			u.afterSummary = "SVG • Minify"
		} else {
			u.afterSummary = fmt.Sprintf("%s • Q%d%% • %s", strings.ToUpper(string(targetFmt)), u.quality, u.t("preview.estimating"))
		}
		u.afterImgW = 0
		u.afterImgH = 0
	case "strip_exif":
		u.afterPreview = u.beforePreview
		u.afterTransparent = false
		if item.Meta.HasPrivacyRisk() {
			u.afterSummary = fmt.Sprintf("0 EXIF/GPS tags (was %d)", item.Meta.TagCount)
		} else {
			u.afterSummary = "Clean • 0 metadata tags"
		}
		u.afterImgW = 0
		u.afterImgH = 0
	case "resize_crop":
		u.afterTransparent = false
		outW, outH := u.computeTargetCropResizeDimsLocked(item)
		u.afterSummary = fmt.Sprintf("%dx%d px", outW, outH)
		u.afterImgW = float64(outW)
		u.afterImgH = float64(outH)
	case "remove_bg":
		u.afterTransparent = u.bgFill == "transparent"
		u.afterSummary = fmt.Sprintf("%s • %s", strings.ToUpper(u.bgFill), u.t("tab.remove_bg"))
		u.afterImgW = 0
		u.afterImgH = 0
	case "edit":
		item := u.currentItemLocked()
		opCount := 0
		if item != nil {
			opCount = len(item.Edits.ActiveOps())
		}
		u.afterTransparent = false
		u.afterSummary = fmt.Sprintf("%s • %d ops", u.t("tab.edit"), opCount)
		u.afterImgW = 0
		u.afterImgH = 0
	}
	u.recalcPreviewDisplayBoundsLocked()
}
