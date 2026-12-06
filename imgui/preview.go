package imgui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/disintegration/imaging"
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

func (u *LiveUI) schedulePreviewLocked(delay time.Duration, session *pluginapi.UISession) {
	if u.closed || session == nil || len(u.items) == 0 {
		return
	}
	u.previewGen++
	gen := u.previewGen
	if u.previewTimer != nil {
		u.previewTimer.Stop()
		u.previewTimer = nil
	}
	if u.previewCancel != nil {
		u.previewCancel()
		u.previewCancel = nil
	}
	if delay <= 0 {
		u.triggerPreviewWorkerLocked(session)
		return
	}
	u.previewTimer = time.AfterFunc(delay, func() {
		u.mu.Lock()
		if u.closed || u.previewGen != gen || len(u.items) == 0 {
			u.mu.Unlock()
			return
		}
		u.triggerPreviewWorkerLocked(session)
		u.mu.Unlock()
	})
}

func (u *LiveUI) triggerPreviewWorkerLocked(session *pluginapi.UISession) {
	if u.closed {
		return
	}
	u.previewPending = true
	if u.previewWorkerRunning {
		return
	}
	u.previewWorkerRunning = true
	u.wg.Add(1)
	go u.runPreviewWorker(session)
}

type previewJobSnapshot struct {
	gen                    uint64
	item                   imgproc.ImageItem
	activeTab              string
	compressMode           string
	targetFormat           imgproc.ImageFormat
	quality                int
	maxSizePreset          string
	autoDownscale          bool
	autoOrient             bool
	resizeMode             imgproc.ResizeMode
	resizeW                int
	resizeH                int
	resizePct              float64
	outW                   int
	outH                   int
	bgMode                 imgproc.BGRemoveMode
	bgTolerance            int
	bgFeather              int
	bgFill                 string
	bgColorHex             string
	bgGradHex2             string
	bgGradAngle            int
	bgImagePath            string
	bgImageBlur            int
	bgKeyHex               string
	bgDecontaminate        bool
	bgEdgeShift            int
	edits                  imgproc.EditStack
	dataDir                string
	sharedToolsDir         string
	customModelPath        string
	customInpaintModelPath string
	customRTPath           string
	removeBGLabel          string
	editLabel              string
	previewImg             image.Image
	beforeAsset            string
	afterSeq               uint64
	assetsDir              string
}

func (u *LiveUI) runPreviewWorker(session *pluginapi.UISession) {
	defer u.wg.Done()
	for {
		u.mu.Lock()
		if u.closed || !u.previewPending || len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
			u.previewPending = false
			u.previewWorkerRunning = false
			u.mu.Unlock()
			return
		}
		u.previewPending = false
		item := u.items[u.selectedIdx]
		rw, _ := strconv.Atoi(u.resizeW)
		rh, _ := strconv.Atoi(u.resizeH)
		rp, _ := strconv.ParseFloat(u.resizePct, 64)
		outW, outH := u.computeTargetCropResizeDimsLocked(item)
		ctx, cancel := context.WithCancel(u.sessionCtx)
		u.previewCancel = cancel

		cachedPreview, _ := u.previewLRU.Get(item.Path)
		beforeAsset, _ := u.beforeAssets.Get(item.Path)
		u.assetSeq++
		nextAfterSeq := u.assetSeq

		snap := previewJobSnapshot{
			gen:                    u.previewGen,
			item:                   item,
			activeTab:              u.activeTab,
			compressMode:           u.compressMode,
			targetFormat:           u.resolvedTargetFormatLocked(item),
			quality:                u.quality,
			maxSizePreset:          u.maxSizePreset,
			autoDownscale:          u.autoDownscale,
			autoOrient:             u.autoOrient,
			resizeMode:             u.resizeMode,
			resizeW:                rw,
			resizeH:                rh,
			resizePct:              rp,
			outW:                   outW,
			outH:                   outH,
			bgMode:                 u.bgMode,
			bgTolerance:            u.bgTolerance,
			bgFeather:              u.bgFeather,
			bgFill:                 u.bgFill,
			bgColorHex:             u.bgColorHex,
			bgGradHex2:             u.bgGradHex2,
			bgGradAngle:            u.bgGradAngle,
			bgImagePath:            u.bgImagePath,
			bgImageBlur:            u.bgImageBlur,
			bgKeyHex:               u.bgKeyHex,
			bgDecontaminate:        u.bgDecontaminate,
			bgEdgeShift:            u.bgEdgeShift,
			edits:                  item.Edits.Clone(),
			dataDir:                u.dataDir,
			sharedToolsDir:         u.sharedToolsDir,
			customModelPath:        u.customModelPath,
			customInpaintModelPath: u.customInpaintModelPath,
			customRTPath:           u.customRTPath,
			removeBGLabel:          u.t("tab.remove_bg"),
			editLabel:              u.t("tab.edit"),
			previewImg:             cachedPreview,
			beforeAsset:            beforeAsset,
			afterSeq:               nextAfterSeq,
			assetsDir:              session.AssetsDir(),
		}
		u.mu.Unlock()

		res := executePreviewJob(ctx, snap)
		wasCanceled := ctx.Err() != nil
		cancel()

		u.mu.Lock()
		if u.previewGen == snap.gen {
			u.previewCancel = nil
		}
		didUpdate := false
		var toRemove []string
		if !u.closed && u.previewGen == snap.gen && !wasCanceled && u.selectedIdx >= 0 && u.selectedIdx < len(u.items) && u.items[u.selectedIdx].Path == snap.item.Path {
			didUpdate = true
			if res.previewImg != nil {
				u.previewLRU.Put(snap.item.Path, res.previewImg)
			}
			if res.beforeAsset != "" {
				evicted := u.beforeAssets.Put(snap.item.Path, res.beforeAsset)
				toRemove = append(toRemove, evicted...)
				u.beforePreview = res.beforeAsset
			}
			if res.reuseBeforeForAfter {
				u.afterPreview = u.beforePreview
			} else if res.afterAsset != "" {
				if u.afterSlotFile != "" && u.afterSlotFile != res.afterAsset {
					toRemove = append(toRemove, u.afterSlotFile)
				}
				u.afterSlotFile = res.afterAsset
				u.afterPreview = res.afterAsset
			}
			if res.afterSummary != "" {
				u.afterSummary = res.afterSummary
			}
			if res.afterImgW > 0 && res.afterImgH > 0 {
				u.afterImgW = res.afterImgW
				u.afterImgH = res.afterImgH
			}
			if snap.activeTab == "edit" {
				u.editPreviewErr = res.editPreviewErr
				u.afterTransparent = res.afterTransparent
			}
			u.recalcPreviewDisplayBoundsLocked()
		} else {
			// Discard unused assets created by canceled/stale preview run.
			if res.afterAsset != "" {
				toRemove = append(toRemove, res.afterAsset)
			}
			if res.beforeAsset != "" {
				toRemove = append(toRemove, res.beforeAsset)
			}
		}
		morePending := u.previewPending && !u.closed
		if !morePending {
			u.previewWorkerRunning = false
		}
		u.mu.Unlock()

		removeAssetFiles(snap.assetsDir, toRemove)

		if didUpdate {
			_ = u.renderSession(session)
		}

		if !morePending {
			return
		}
	}
}

type previewJobResult struct {
	previewImg          image.Image
	beforeAsset         string
	reuseBeforeForAfter bool
	afterAsset          string
	afterSummary        string
	afterImgW           float64
	afterImgH           float64
	afterTransparent    bool
	editPreviewErr      string
}

func executePreviewJob(ctx context.Context, snap previewJobSnapshot) previewJobResult {
	var out previewJobResult
	if ctx.Err() != nil {
		return out
	}

	previewImg := snap.previewImg
	if previewImg == nil {
		decoded, _, err := imgproc.DecodeImage(snap.item.Path, previewBitmapMaxDim, previewBitmapMaxDim)
		if err != nil || ctx.Err() != nil {
			return out
		}
		if snap.autoOrient && snap.item.Meta.Orientation > 1 {
			decoded = imgproc.ApplyOrientation(decoded, snap.item.Meta.Orientation)
		}
		b := decoded.Bounds()
		if max(b.Dx(), b.Dy()) > previewBitmapMaxDim {
			previewImg = imaging.Fit(decoded, previewBitmapMaxDim, previewBitmapMaxDim, imaging.Linear)
		} else {
			previewImg = decoded
		}
		out.previewImg = previewImg
	}

	if snap.beforeAsset == "" && snap.assetsDir != "" && previewImg != nil {
		if data, err := encodeFastPNG(previewImg); err == nil {
			name := fmt.Sprintf("before_%s.png", pathHash(snap.item.Path))
			if writeAssetAtomic(snap.assetsDir, name, data) == nil {
				out.beforeAsset = name
			}
		}
	}

	if ctx.Err() != nil {
		return out
	}

	switch snap.activeTab {
	case "compress":
		out.reuseBeforeForAfter = true
		if snap.targetFormat == imgproc.FormatSVG {
			out.afterSummary = "SVG • Minify"
			return out
		}
		estBytes, exact := estimateCompressedSize(ctx, previewImg, snap.item, snap.targetFormat, snap.quality, snap.maxSizePreset, snap.autoDownscale)
		if ctx.Err() != nil {
			return out
		}
		if estBytes > 0 {
			prefix := "~"
			if exact {
				prefix = ""
			}
			out.afterSummary = fmt.Sprintf("%s • Q%d%% • %s%s", strings.ToUpper(string(snap.targetFormat)), snap.quality, prefix, humanBytes(estBytes))
		} else {
			out.afterSummary = fmt.Sprintf("%s • Q%d%%", strings.ToUpper(string(snap.targetFormat)), snap.quality)
		}

	case "strip_exif":
		out.reuseBeforeForAfter = true

	case "resize_crop":
		if previewImg == nil {
			return out
		}
		afterImg := imgproc.ApplyRotateCropResize(previewImg, snap.item.Crop, snap.item.RotateDeg, snap.item.FlipH, imgproc.ResizeSpec{
			Mode: imgproc.ResizeNone,
		})
		if snap.resizeMode == imgproc.ResizeExact && (snap.resizeW > 0 || snap.resizeH > 0) {
			aw, ah := imgproc.ComputeOutputDimensions(
				afterImg.Bounds().Dx(),
				afterImg.Bounds().Dy(),
				1,
				0,
				false,
				imgproc.DefaultCropRect(),
				imgproc.ResizeSpec{Mode: imgproc.ResizeExact, Width: snap.resizeW, Height: snap.resizeH},
			)
			fw, fh := fitToBox(float64(aw), float64(ah), previewBitmapMaxDim, previewBitmapMaxDim, 1.0)
			afterImg = imaging.Resize(afterImg, max(1, int(math.Round(fw))), max(1, int(math.Round(fh))), imaging.Linear)
		}
		if snap.assetsDir != "" {
			if data, err := encodeFastPNG(afterImg); err == nil {
				name := fmt.Sprintf("after_%d.png", snap.afterSeq)
				if writeAssetAtomic(snap.assetsDir, name, data) == nil {
					out.afterAsset = name
				}
			}
		}
		out.afterImgW = float64(max(snap.outW, 1))
		out.afterImgH = float64(max(snap.outH, 1))
		out.afterSummary = fmt.Sprintf("%dx%d px", snap.outW, snap.outH)

	case "remove_bg":
		if previewImg == nil {
			return out
		}
		kr, kg, kb := uint8(255), uint8(255), uint8(255)
		if c, err := imgproc.ParseHexColor(snap.bgKeyHex); err == nil {
			kr, kg, kb = c.R, c.G, c.B
		}
		spec := imgproc.BGRemoveSpec{
			Mode:               snap.bgMode,
			Tolerance:          snap.bgTolerance,
			Feather:            snap.bgFeather,
			KeyR:               kr,
			KeyG:               kg,
			KeyB:               kb,
			BgFill:             snap.bgFill,
			BgColorHex:         snap.bgColorHex,
			BgGradHex2:         snap.bgGradHex2,
			BgGradAngle:        snap.bgGradAngle,
			BgImagePath:        snap.bgImagePath,
			BgImageBlur:        float64(snap.bgImageBlur),
			DecontaminateEdges: snap.bgDecontaminate,
			EdgeShift:          snap.bgEdgeShift,
			ModelPath:          snap.customModelPath,
			RuntimePath:        snap.customRTPath,
			DataDir:            snap.dataDir,
			SharedToolsDir:     snap.sharedToolsDir,
		}
		var afterImg image.Image = previewImg
		if snap.bgMode == imgproc.BGRemoveAISubject {
			fg, err := imgproc.RemoveBackgroundAI(ctx, previewImg, spec, snap.dataDir)
			if err != nil {
				if errors.Is(err, imgproc.ErrMissingAIModel) {
					out.reuseBeforeForAfter = true
					out.afterSummary = "AI Model Required"
					return out
				}
				if errors.Is(err, imgproc.ErrInvalidAIModel) {
					out.reuseBeforeForAfter = true
					out.afterSummary = "Invalid AI model"
					return out
				}
				if ctx.Err() != nil {
					return out
				}
				out.reuseBeforeForAfter = true
				out.afterSummary = err.Error()
				return out
			}
			comp, cerr := imgproc.CompositeBackgroundWithSpec(ctx, fg, spec)
			if cerr != nil {
				if ctx.Err() != nil {
					return out
				}
				out.reuseBeforeForAfter = true
				out.afterSummary = cerr.Error()
				return out
			}
			afterImg = comp
		} else if fg, err := imgproc.RemoveBackgroundPureGo(ctx, previewImg, spec); err == nil {
			comp, cerr := imgproc.CompositeBackgroundWithSpec(ctx, fg, spec)
			if cerr != nil {
				if ctx.Err() != nil {
					return out
				}
				out.reuseBeforeForAfter = true
				out.afterSummary = cerr.Error()
				return out
			}
			afterImg = comp
		}
		if ctx.Err() != nil {
			return out
		}
		if snap.assetsDir != "" {
			if data, err := encodeFastPNG(afterImg); err == nil {
				name := fmt.Sprintf("after_%d.png", snap.afterSeq)
				if writeAssetAtomic(snap.assetsDir, name, data) == nil {
					out.afterAsset = name
				}
			}
		}
		ab := afterImg.Bounds()
		out.afterImgW = float64(max(ab.Dx(), 1))
		out.afterImgH = float64(max(ab.Dy(), 1))
		out.afterSummary = fmt.Sprintf("%s • %s", strings.ToUpper(snap.bgFill), snap.removeBGLabel)

	case "edit":
		if previewImg == nil {
			return out
		}
		workImg := imgproc.ApplyRotateCropResize(previewImg, snap.item.Crop, snap.item.RotateDeg, snap.item.FlipH, imgproc.ResizeSpec{
			Mode: imgproc.ResizeNone,
		})
		aiSpec := imgproc.InpaintAISpec{
			ModelPath:      snap.customInpaintModelPath,
			RuntimePath:    snap.customRTPath,
			DataDir:        snap.dataDir,
			SharedToolsDir: snap.sharedToolsDir,
		}
		afterImg, err := imgproc.ApplyEditStack(ctx, workImg, snap.edits, aiSpec)
		if err != nil {
			out.reuseBeforeForAfter = true
			if errors.Is(err, imgproc.ErrMissingInpaintModel) {
				out.afterSummary = "Inpaint AI Model Required"
				out.editPreviewErr = "Inpaint AI Model Required"
				return out
			}
			if errors.Is(err, imgproc.ErrInvalidAIModel) {
				out.afterSummary = "Invalid Inpaint AI model"
				out.editPreviewErr = "Invalid Inpaint AI model"
				return out
			}
			if ctx.Err() != nil {
				return out
			}
			out.afterSummary = mapImgprocError(nil, err)
			out.editPreviewErr = out.afterSummary
			return out
		}
		if ctx.Err() != nil {
			return out
		}
		out.afterTransparent = imageHasTransparency(afterImg)
		if snap.assetsDir != "" {
			if data, err := encodeFastPNG(afterImg); err == nil {
				name := fmt.Sprintf("after_%d.png", snap.afterSeq)
				if writeAssetAtomic(snap.assetsDir, name, data) == nil {
					out.afterAsset = name
				}
			}
		}
		ab := afterImg.Bounds()
		out.afterImgW = float64(max(ab.Dx(), 1))
		out.afterImgH = float64(max(ab.Dy(), 1))
		out.afterSummary = fmt.Sprintf("%s • %d ops", snap.editLabel, len(snap.edits.ActiveOps()))
	}
	return out
}

func estimateCompressedSize(
	ctx context.Context,
	estImg image.Image,
	item imgproc.ImageItem,
	targetFmt imgproc.ImageFormat,
	quality int,
	maxSizePreset string,
	autoDownscale bool,
) (int64, bool) {
	if estImg == nil || ctx.Err() != nil {
		return 0, false
	}
	eb := estImg.Bounds()
	estPixels := float64(max(eb.Dx()*eb.Dy(), 1))
	origPixels := float64(max(item.Width*item.Height, 1))
	scaleFactor := 1.0
	exact := true
	if origPixels > estPixels*1.05 {
		scaleFactor = math.Pow(origPixels/estPixels, 0.85)
		exact = false
	}

	var maxBytes int64
	switch maxSizePreset {
	case "500kb":
		maxBytes = 500 * 1024
	case "1mb":
		maxBytes = 1024 * 1024
	case "2mb":
		maxBytes = 2 * 1024 * 1024
	case "5mb":
		maxBytes = 5 * 1024 * 1024
	}

	opts := imgproc.EncodeOptions{
		Quality:     quality,
		FastPreview: true,
	}

	if maxBytes > 0 {
		scaledMax := max(1024, int64(float64(maxBytes)/scaleFactor))
		if b, err := imgproc.EncodeWithinTargetBytesWithOptions(ctx, estImg, targetFmt, opts, scaledMax, autoDownscale); err == nil {
			est := int64(float64(len(b)) * scaleFactor)
			if est > maxBytes {
				est = maxBytes
			}
			return est, exact
		}
	}

	var encBuf bytes.Buffer
	if err := imgproc.EncodeImageWithOptions(&encBuf, estImg, targetFmt, opts); err != nil {
		return 0, false
	}
	return int64(float64(encBuf.Len()) * scaleFactor), exact
}

func imageHasTransparency(img image.Image) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	if b.Empty() {
		return false
	}
	stepX := max(1, b.Dx()/64)
	stepY := max(1, b.Dy()/64)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xffff {
				return true
			}
		}
	}
	return false
}
