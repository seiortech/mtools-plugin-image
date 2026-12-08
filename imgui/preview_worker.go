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
		if data, err := imgproc.EncodeFastPNG(previewImg); err == nil {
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
			if data, err := imgproc.EncodeFastPNG(afterImg); err == nil {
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
				out.afterSummary = pluginapi.RedactString(err.Error())
				return out
			}
			comp, cerr := imgproc.CompositeBackgroundWithSpec(ctx, fg, spec)
			if cerr != nil {
				if ctx.Err() != nil {
					return out
				}
				out.reuseBeforeForAfter = true
				out.afterSummary = pluginapi.RedactString(cerr.Error())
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
				out.afterSummary = pluginapi.RedactString(cerr.Error())
				return out
			}
			afterImg = comp
		}
		if ctx.Err() != nil {
			return out
		}
		if snap.assetsDir != "" {
			if data, err := imgproc.EncodeFastPNG(afterImg); err == nil {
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
			if data, err := imgproc.EncodeFastPNG(afterImg); err == nil {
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
