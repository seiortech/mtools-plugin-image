package imgui

import (
	"math"
	"strconv"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) handleCompressEventLocked(event pluginapi.UIEvent) eventOutcome {
	switch event.Node {
	case "btn.compress_adv_toggle":
		u.compressShowAdvanced = !u.compressShowAdvanced
		return handledOutcome(true, -1)

	case "chk.apply_edits":
		u.applyEditsToExport = !u.applyEditsToExport
		return handledOutcome(true, -1)

	case "compress.mode":
		switch event.Value {
		case "compress_only":
			u.compressMode = "compress_only"
			u.targetFormat = imgproc.FormatOriginal
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		case "convert":
			u.compressMode = "convert"
			if u.targetFormat == imgproc.FormatOriginal {
				u.targetFormat = imgproc.FormatWebP
			}
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)

	case "compress.format":
		switch event.Value {
		case "original":
			u.compressMode = "compress_only"
			u.targetFormat = imgproc.FormatOriginal
		case "webp":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatWebP
		case "avif":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatAVIF
		case "png":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatPNG
		case "jpg":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatJPG
		case "gif":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatGIF
		case "bmp":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatBMP
		case "tiff":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatTIFF
		case "ico":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatICO
		case "svg":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatSVG
		}
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)

	case "fmt.original":
		u.compressMode = "compress_only"
		u.targetFormat = imgproc.FormatOriginal
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "fmt.webp":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatWebP
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "fmt.avif":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatAVIF
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "fmt.png":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatPNG
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "fmt.jpg":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatJPG
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "fmt.svg":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatSVG
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)

	case "slider.quality":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			q := clampInt(int(math.Round(v)), 10, 100)
			if q != u.quality {
				u.quality = q
				u.qualityDirty = true
				u.syncSelectedPreviewFromCacheLocked()
				delay := 120 * time.Millisecond
				if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
					if u.resolvedTargetFormatLocked(u.items[u.selectedIdx]) == imgproc.FormatAVIF {
						delay = 250 * time.Millisecond
					}
				}
				return handledOutcome(true, delay)
			}
			return handledOutcome(false, -1)
		}
		return handledOutcome(true, -1)

	case "compress.maxsize":
		switch event.Value {
		case "none", "500kb", "1mb", "2mb", "5mb":
			u.maxSizePreset = event.Value
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)
	case "maxsize.none":
		u.maxSizePreset = "none"
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "maxsize.500kb":
		u.maxSizePreset = "500kb"
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "maxsize.1mb":
		u.maxSizePreset = "1mb"
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "maxsize.2mb":
		u.maxSizePreset = "2mb"
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "maxsize.5mb":
		u.maxSizePreset = "5mb"
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)

	case "chk.auto_downscale":
		u.autoDownscale = !u.autoDownscale
		if u.maxSizePreset != "none" {
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)
	case "chk.skip_larger":
		u.skipIfLarger = !u.skipIfLarger
		return handledOutcome(true, -1)

	case "preset.web":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatWebP
		u.quality = 80
		u.qualityDirty = true
		u.skipIfLarger = true
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "preset.social_jpg", "preset.social":
		u.activeTab = "resize_crop"
		u.resizeMode = imgproc.ResizeFit
		u.resizeW = "1080"
		u.resizeH = "1080"
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "preset.avatar_512":
		u.activeTab = "resize_crop"
		u.resizeMode = imgproc.ResizeFit
		u.resizeW = "512"
		u.resizeH = "512"
		u.cropAspect = "1:1"
		u.applyAspectToSelectedLocked(1, 1)
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "preset.avif_small":
		u.activeTab = "compress"
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatAVIF
		u.quality = 62
		u.qualityDirty = true
		u.skipIfLarger = true
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "preset.email":
		u.activeTab = "compress"
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatJPG
		u.quality = 80
		u.qualityDirty = true
		u.maxSizePreset = "2mb"
		u.autoDownscale = true
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "preset.archival_png", "preset.archive":
		u.activeTab = "compress"
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatPNG
		u.skipIfLarger = false
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "preset.privacy":
		u.activeTab = "strip_exif"
		u.losslessStrip = true
		u.preserveICC = true
		u.preserveDirty = true
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	}
	return eventOutcome{}
}

func (u *LiveUI) resolvedTargetFormatLocked(item imgproc.ImageItem) imgproc.ImageFormat {
	targetFmt := u.targetFormat
	if u.compressMode == "compress_only" || targetFmt == imgproc.FormatOriginal {
		targetFmt = item.Format
	}
	if targetFmt == "" {
		targetFmt = imgproc.FormatWebP
	}
	return targetFmt
}
