package imgui

import (
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) handleResizeCropEventLocked(event pluginapi.UIEvent) eventOutcome {
	switch event.Node {
	case "resize.mode":
		switch event.Value {
		case "none":
			u.resizeMode = imgproc.ResizeNone
		case "fit":
			u.resizeMode = imgproc.ResizeFit
		case "exact":
			u.resizeMode = imgproc.ResizeExact
		case "percent":
			u.resizeMode = imgproc.ResizePercent
		}
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "rmode.none":
		u.resizeMode = imgproc.ResizeNone
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "rmode.fit":
		u.resizeMode = imgproc.ResizeFit
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "rmode.exact":
		u.resizeMode = imgproc.ResizeExact
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "rmode.percent":
		u.resizeMode = imgproc.ResizePercent
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "input.width":
		u.resizeW = strings.TrimSpace(event.Value)
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 120*time.Millisecond)
	case "input.height":
		u.resizeH = strings.TrimSpace(event.Value)
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 120*time.Millisecond)
	case "input.percent":
		u.resizePct = strings.TrimSpace(event.Value)
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 120*time.Millisecond)

	case "crop.aspect":
		switch event.Value {
		case "free":
			u.cropAspect = "free"
		case "1:1":
			u.cropAspect = "1:1"
			u.applyAspectToSelectedLocked(1, 1)
		case "4:3":
			u.cropAspect = "4:3"
			u.applyAspectToSelectedLocked(4, 3)
		case "16:9":
			u.cropAspect = "16:9"
			u.applyAspectToSelectedLocked(16, 9)
		case "3:2":
			u.cropAspect = "3:2"
			u.applyAspectToSelectedLocked(3, 2)
		}
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)

	case "aspect.free":
		u.cropAspect = "free"
		return handledOutcome(true, -1)
	case "aspect.1_1":
		u.cropAspect = "1:1"
		u.applyAspectToSelectedLocked(1, 1)
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "aspect.4_3":
		u.cropAspect = "4:3"
		u.applyAspectToSelectedLocked(4, 3)
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "aspect.16_9":
		u.cropAspect = "16:9"
		u.applyAspectToSelectedLocked(16, 9)
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "aspect.3_2":
		u.cropAspect = "3:2"
		u.applyAspectToSelectedLocked(3, 2)
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)

	case "btn.rotate_cw":
		if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
			u.items[u.selectedIdx].RotateDeg = (u.items[u.selectedIdx].RotateDeg + 90) % 360
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)
	case "btn.flip_h":
		if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
			u.items[u.selectedIdx].FlipH = !u.items[u.selectedIdx].FlipH
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)
	case "btn.crop_reset":
		if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
			u.items[u.selectedIdx].Crop = imgproc.DefaultCropRect()
			u.items[u.selectedIdx].RotateDeg = 0
			u.items[u.selectedIdx].FlipH = false
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)
	case "btn.apply_aspect_all":
		if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
			hasRatio, ratio := cropAspectRatio(u.cropAspect)
			if !hasRatio {
				c := u.items[u.selectedIdx].Crop
				for i := range u.items {
					u.items[i].Crop = c
				}
			} else {
				for i := range u.items {
					u.items[i].Crop = centeredAspectCrop(u.items[i], ratio, u.autoOrient)
				}
			}
			u.statusMsg = u.t("crop.applied_all")
		}
		return handledOutcome(true, -1)

	case "crop.box":
		u.handleCropDragLocked(event)
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	}
	return eventOutcome{}
}

func (u *LiveUI) computeTargetCropResizeDimsLocked(item imgproc.ImageItem) (int, int) {
	rw, _ := strconv.Atoi(u.resizeW)
	rh, _ := strconv.Atoi(u.resizeH)
	rp, _ := strconv.ParseFloat(u.resizePct, 64)
	return imgproc.ComputeOutputDimensions(
		item.Width,
		item.Height,
		item.Meta.Orientation,
		item.RotateDeg,
		u.autoOrient,
		item.Crop,
		imgproc.ResizeSpec{
			Mode:       u.resizeMode,
			Width:      rw,
			Height:     rh,
			Percent:    rp,
			KeepAspect: true,
		},
	)
}

func (u *LiveUI) handleCropDragLocked(event pluginapi.UIEvent) {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) || u.beforeW <= 0 || u.beforeH <= 0 {
		return
	}
	parts := strings.Split(event.Value, ",")
	c := u.items[u.selectedIdx].Crop
	switch len(parts) {
	case 2:
		x, err1 := strconv.ParseFloat(parts[0], 64)
		y, err2 := strconv.ParseFloat(parts[1], 64)
		if err1 == nil && err2 == nil {
			c.X = x / u.beforeW
			c.Y = y / u.beforeH
		}
	case 4:
		x, err1 := strconv.ParseFloat(parts[0], 64)
		y, err2 := strconv.ParseFloat(parts[1], 64)
		w, err3 := strconv.ParseFloat(parts[2], 64)
		h, err4 := strconv.ParseFloat(parts[3], 64)
		if err1 == nil && err2 == nil && err3 == nil && err4 == nil {
			c.X = x / u.beforeW
			c.Y = y / u.beforeH
			c.W = w / u.beforeW
			c.H = h / u.beforeH
		}
	}
	u.items[u.selectedIdx].Crop = c.Clamp()
}

func centeredAspectCrop(item imgproc.ImageItem, targetAspect float64, autoOrient bool) imgproc.CropRect {
	w, h := float64(item.Width), float64(item.Height)
	if autoOrient && item.Meta.Orientation >= 5 && item.Meta.Orientation <= 8 {
		w, h = h, w
	}
	if item.RotateDeg%180 != 0 {
		w, h = h, w
	}
	if w <= 0 || h <= 0 || targetAspect <= 0 {
		return imgproc.DefaultCropRect()
	}
	imgAspect := w / h
	var nw, nh float64
	if imgAspect > targetAspect {
		nh = 0.9
		nw = nh * targetAspect / imgAspect
	} else {
		nw = 0.9
		nh = nw * imgAspect / targetAspect
	}
	return imgproc.CropRect{
		X: (1 - nw) / 2,
		Y: (1 - nh) / 2,
		W: nw,
		H: nh,
	}.Clamp()
}

func (u *LiveUI) applyAspectToSelectedLocked(rw, rh float64) {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) || u.beforeW <= 0 || u.beforeH <= 0 || rw <= 0 || rh <= 0 {
		return
	}
	imgAspect := u.beforeW / u.beforeH
	targetAspect := rw / rh
	var nw, nh float64
	if imgAspect > targetAspect {
		nh = 0.9
		nw = nh * targetAspect / imgAspect
	} else {
		nw = 0.9
		nh = nw * imgAspect / targetAspect
	}
	u.items[u.selectedIdx].Crop = imgproc.CropRect{
		X: (1 - nw) / 2,
		Y: (1 - nh) / 2,
		W: nw,
		H: nh,
	}.Clamp()
}
