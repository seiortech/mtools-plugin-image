package imgui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const paletteAssetName = "palette_swatches.png"

var editPaletteHexes = [14]string{
	"#1F2822", "#FFFFFF", "#D93829", "#E67E22", "#F1C40F", "#2F5D3A", "#4A5D45",
	"#1432B4", "#0EA5E9", "#7C3AED", "#DB2777", "#6B8064", "#DCE6D5", "#64748B",
}

func (u *LiveUI) initEditDefaults() {
	u.editTool = "eraser"
	u.editBrushMode = imgproc.BrushPaint
	u.editCalloutNext = 1
	u.editColorHex = "#D93829"
	u.editColor2Hex = "#4A5D45"
	u.editGradAngle = 45
	u.editBrushSize = 24
	u.editOpacity = 100
	u.editInpaintEngine = imgproc.InpaintEngineTelea
	u.editAutoFillLoops = true
	u.editFillMode = "bucket"
	u.editFillTolerance = 24
	u.editRedactMode = imgproc.RedactPixelate
	u.editRedactRegion = "box"
	u.editRedactStrength = 16
	u.editShapeKind = imgproc.ShapeArrow
	u.editShapeStroke = 4
	u.editTextFont = imgproc.FontBold
	u.editTextSize = 28
	u.editTextDraft = "Label"
	u.editTextBoxHex = "#1F2822"
	u.editTextOutline = true
	u.inpaintPreset = imgproc.InpaintPresetLaMa
}

func (u *LiveUI) refreshInpaintAIStatusLocked() {
	mPath, rtPath := imgproc.ResolveInpaintModelComponentsIn(u.sharedToolsDir, u.dataDir, u.customInpaintModelPath, u.customRTPath)
	u.inpaintModelFound = mPath != ""
	u.inpaintRuntimeFound = rtPath != ""
	u.inpaintModelReady = u.inpaintModelFound && u.inpaintRuntimeFound
}

func (u *LiveUI) ensurePaletteAssetLocked(session *pluginapi.UISession) {
	if u.paletteAsset != "" || session == nil || session.AssetsDir() == "" {
		return
	}
	const (
		cols  = 7
		rows  = 2
		cellW = 40
		cellH = 32
		imgW  = cols * cellW
		imgH  = rows * cellH
	)
	img := image.NewNRGBA(image.Rect(0, 0, imgW, imgH))
	border := color.NRGBA{R: 31, G: 40, B: 34, A: 255}
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			idx := r*cols + c
			col, err := imgproc.ParseHexColor(editPaletteHexes[idx])
			if err != nil {
				col = color.RGBA{R: 31, G: 40, B: 34, A: 255}
			}
			x0, y0 := c*cellW, r*cellH
			for y := y0; y < y0+cellH; y++ {
				rowOff := y * img.Stride
				for x := x0; x < x0+cellW; x++ {
					o := rowOff + x*4
					if x == x0 || x == x0+cellW-1 || y == y0 || y == y0+cellH-1 {
						img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = border.R, border.G, border.B, border.A
					} else {
						img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = col.R, col.G, col.B, 255
					}
				}
			}
		}
	}
	if data, err := imgproc.EncodeFastPNG(img); err == nil {
		if writeAssetAtomic(session.AssetsDir(), paletteAssetName, data) == nil {
			u.paletteAsset = paletteAssetName
		}
	}
}

func (u *LiveUI) nextEditOpIDLocked() string {
	u.editOpSeq++
	return fmt.Sprintf("op_%d", u.editOpSeq)
}

func (u *LiveUI) currentItemLocked() *imgproc.ImageItem {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		return nil
	}
	return &u.items[u.selectedIdx]
}

func parseCanvasPoints(val string, canvasW, canvasH float64) []imgproc.PointNorm {
	if canvasW <= 0 || canvasH <= 0 || strings.TrimSpace(val) == "" {
		return nil
	}
	parts := strings.Split(val, ";")
	pts := make([]imgproc.PointNorm, 0, len(parts))
	for _, p := range parts {
		xy := strings.Split(strings.TrimSpace(p), ",")
		if len(xy) != 2 {
			continue
		}
		x, err1 := strconv.ParseFloat(strings.TrimSpace(xy[0]), 64)
		y, err2 := strconv.ParseFloat(strings.TrimSpace(xy[1]), 64)
		if err1 != nil || err2 != nil {
			continue
		}
		pts = append(pts, imgproc.PointNorm{
			X: clampFloat(x/canvasW, 0, 1),
			Y: clampFloat(y/canvasH, 0, 1),
		})
	}
	return pts
}

func (u *LiveUI) activeEditCanvasDimsLocked() (float64, float64) {
	if u.afterW > 0 && u.afterH > 0 {
		return u.afterW, u.afterH
	}
	return max(u.beforeW, 120), max(u.beforeH, 120)
}

func (u *LiveUI) sampleCachedColorAtLocked(pt imgproc.PointNorm) (string, bool) {
	it := u.currentItemLocked()
	if it == nil {
		return "", false
	}
	img, ok := u.previewLRU.Get(it.Path)
	if !ok || img == nil {
		return "", false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return "", false
	}
	px := clampInt(int(math.Round(pt.X*float64(w-1))), 0, w-1)
	py := clampInt(int(math.Round(pt.Y*float64(h-1))), 0, h-1)
	r, g, bl, _ := img.At(b.Min.X+px, b.Min.Y+py).RGBA()
	return fmt.Sprintf("#%02X%02X%02X", uint8(r>>8), uint8(g>>8), uint8(bl>>8)), true
}

func (u *LiveUI) commitPendingInpaintLocked(session *pluginapi.UISession) (bool, time.Duration) {
	it := u.currentItemLocked()
	if it == nil || len(u.pendingMaskStrokes) == 0 {
		return false, -1
	}
	strokes := make([]imgproc.MaskStroke, len(u.pendingMaskStrokes))
	for i, st := range u.pendingMaskStrokes {
		cp := st
		cp.Points = append([]imgproc.PointNorm(nil), st.Points...)
		strokes[i] = cp
	}
	it.Edits.Push(imgproc.EditOp{
		ID:    u.nextEditOpIDLocked(),
		Kind:  imgproc.EditOpInpaint,
		Label: fmt.Sprintf("%s (%s)", u.t("edit.tool_eraser"), string(u.editInpaintEngine)),
		Inpaint: &imgproc.InpaintOp{
			Engine:        u.editInpaintEngine,
			Strokes:       strokes,
			AutoFillLoops: u.editAutoFillLoops,
			DilatePx:      2,
		},
	})
	u.pendingMaskStrokes = nil
	if session != nil {
		session.Logger().Info("object removal queued",
			"component", "edit",
			"engine", string(u.editInpaintEngine),
			"strokes", len(strokes),
		)
	}
	return true, 0
}

func (u *LiveUI) startInpaintDownloadLocked(preset imgproc.InpaintModelPreset, session *pluginapi.UISession) {
	dlCtx, dlCancel := context.WithCancel(u.sessionCtx)
	u.downloadingInpaint = true
	u.inpaintDownloadCancel = dlCancel
	u.inpaintPreset = preset
	u.progressDone = 0
	u.progressTotal = 100
	u.progressMsg = u.t("inpaint.downloading")
	u.wg.Add(1)
	go u.runDownloadInpaintModel(dlCtx, preset, session)
}

func (u *LiveUI) runDownloadInpaintModel(ctx context.Context, preset imgproc.InpaintModelPreset, session *pluginapi.UISession) {
	defer u.wg.Done()
	u.mu.Lock()
	sharedDir := u.sharedToolsDir
	if sharedDir == "" && session != nil {
		sharedDir = session.SharedToolsDir()
	}
	dataDir := u.dataDir
	customModel := u.customInpaintModelPath
	customRT := u.customRTPath
	u.mu.Unlock()

	if session != nil {
		session.Logger().Info("inpaint model download started", "component", "inpaint", "preset", string(preset))
	}

	modelPath, rtPath, err := imgproc.FetchInpaintModelAndRuntimePaths(
		ctx,
		sharedDir,
		dataDir,
		customModel,
		customRT,
		preset,
		imgproc.ModelFetcherConfig{},
		func(done, total float64, stage string) {
			u.mu.Lock()
			u.progressDone = int(done)
			u.progressTotal = max(int(total), 1)
			u.progressMsg = stage
			u.mu.Unlock()
			u.renderThrottled(session, false)
		},
	)

	u.mu.Lock()
	u.downloadingInpaint = false
	u.inpaintDownloadCancel = nil
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			if errors.Is(err, imgproc.ErrInvalidAIModel) {
				u.errorMsg = u.t("inpaint.err_invalid_model")
			} else {
				u.errorMsg = u.formatAIDownloadError(err)
			}
			if session != nil {
				session.Logger().Error("inpaint model download failed", "component", "inpaint", "preset", string(preset), "err", pluginapi.RedactString(err.Error()))
			}
		} else if session != nil {
			session.Logger().Info("inpaint model download canceled", "component", "inpaint")
		}
		u.progressMsg = ""
	} else {
		u.customInpaintModelPath = modelPath
		if rtPath != "" {
			u.customRTPath = rtPath
		}
		u.refreshAIStatusLocked()
		u.refreshInpaintAIStatusLocked()
		u.statusMsg = u.t("inpaint.ai_ready")
		u.progressMsg = ""
		if session != nil {
			session.Logger().Info("inpaint model ready", "component", "inpaint", "preset", string(preset))
		}
		if len(u.items) > 0 {
			u.schedulePreviewLocked(0, session)
		}
	}
	u.mu.Unlock()
	u.renderThrottled(session, true)
}
