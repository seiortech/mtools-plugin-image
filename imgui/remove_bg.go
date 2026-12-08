package imgui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) refreshAIStatusLocked() {
	mPath, rtPath := imgproc.ResolveAIModelComponentsIn(u.sharedToolsDir, u.dataDir, u.customModelPath, u.customRTPath)
	u.aiModelFound = mPath != ""
	u.aiRuntimeFound = rtPath != ""
	u.aiModelReady = u.aiModelFound && u.aiRuntimeFound
}

func (u *LiveUI) handleRemoveBGEventLocked(event pluginapi.UIEvent, session *pluginapi.UISession) eventOutcome {
	switch event.Node {
	case "btn.bg_adv_toggle":
		u.bgShowAdvanced = !u.bgShowAdvanced
		return handledOutcome(true, -1)

	case "bg.mode":
		switch event.Value {
		case string(imgproc.BGRemoveCornerFlood):
			u.bgMode = imgproc.BGRemoveCornerFlood
		case string(imgproc.BGRemovePaperLuminance):
			u.bgMode = imgproc.BGRemovePaperLuminance
		case string(imgproc.BGRemoveColorKey):
			u.bgMode = imgproc.BGRemoveColorKey
		case string(imgproc.BGRemoveAISubject):
			u.bgMode = imgproc.BGRemoveAISubject
		}
		return handledOutcome(true, 15*time.Millisecond)
	case "bg.corner_flood":
		u.bgMode = imgproc.BGRemoveCornerFlood
		return handledOutcome(true, 15*time.Millisecond)
	case "bg.paper_luminance":
		u.bgMode = imgproc.BGRemovePaperLuminance
		return handledOutcome(true, 15*time.Millisecond)
	case "bg.color_key":
		u.bgMode = imgproc.BGRemoveColorKey
		return handledOutcome(true, 15*time.Millisecond)
	case "bg.ai_subject":
		u.bgMode = imgproc.BGRemoveAISubject
		return handledOutcome(true, 15*time.Millisecond)

	case "slider.tolerance":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			tVal := clampInt(int(math.Round(v)), 1, 100)
			if tVal != u.bgTolerance {
				u.bgTolerance = tVal
				return handledOutcome(true, 120*time.Millisecond)
			}
			return handledOutcome(false, -1)
		}
		return handledOutcome(true, -1)

	case "slider.feather":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			fVal := clampInt(int(math.Round(v)), 0, 30)
			if fVal != u.bgFeather {
				u.bgFeather = fVal
				return handledOutcome(true, 120*time.Millisecond)
			}
			return handledOutcome(false, -1)
		}
		return handledOutcome(true, -1)

	case "bg.fill":
		switch event.Value {
		case "transparent", "white", "sage", "solid", "gradient", "image":
			u.bgFill = event.Value
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)

	case "bg.color_hex":
		hex := strings.TrimSpace(event.Value)
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgColorHex = strings.ToUpper(hex)
			u.bgColorErr = ""
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		} else if hex == "" {
			u.bgColorHex = "#E4EBE2"
			u.bgColorErr = ""
		} else {
			u.bgColorErr = u.t("edit.invalid_hex")
		}
		return handledOutcome(true, -1)

	case "bg.grad_hex2":
		hex := strings.TrimSpace(event.Value)
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgGradHex2 = strings.ToUpper(hex)
			u.bgColorErr = ""
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		} else if hex == "" {
			u.bgGradHex2 = "#6B8064"
			u.bgColorErr = ""
		} else {
			u.bgColorErr = u.t("edit.invalid_hex")
		}
		return handledOutcome(true, -1)

	case "bg.key_hex":
		hex := strings.TrimSpace(event.Value)
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgKeyHex = strings.ToUpper(hex)
			u.bgColorErr = ""
			return handledOutcome(true, 15*time.Millisecond)
		} else if hex != "" {
			u.bgColorErr = u.t("edit.invalid_hex")
		}
		return handledOutcome(true, -1)

	case "btn.bg_key_eyedropper", "btn.bg_eyedropper":
		u.bgKeyEyedropper = !u.bgKeyEyedropper
		return handledOutcome(true, -1)

	case "chk.bg_decontaminate", "bg.decontaminate":
		u.bgDecontaminate = !u.bgDecontaminate
		return handledOutcome(true, 15*time.Millisecond)

	case "slider.bg_edge_shift", "bg.edge_shift":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			sVal := clampInt(int(math.Round(v)), -4, 4)
			if sVal != u.bgEdgeShift {
				u.bgEdgeShift = sVal
				return handledOutcome(true, 120*time.Millisecond)
			}
			return handledOutcome(false, -1)
		}
		return handledOutcome(true, -1)

	case "btn.toggle_model_manager", "btn.ai_models_toggle":
		u.showModelManager = !u.showModelManager
		return handledOutcome(true, -1)

	case "bg.grad_angle":
		if v, err := strconv.Atoi(strings.TrimSpace(event.Value)); err == nil {
			u.bgGradAngle = ((v % 360) + 360) % 360
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)

	case "bg.image_pick":
		if p := strings.TrimSpace(event.Value); p != "" {
			u.bgImagePath = p
			u.bgFill = "image"
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)

	case "slider.bg_blur":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.bgImageBlur = clampInt(int(math.Round(v)), 0, 40)
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)

	case "bgfill.transparent":
		u.bgFill = "transparent"
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "bgfill.white":
		u.bgFill = "white"
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)
	case "bgfill.sage":
		u.bgFill = "sage"
		u.syncSelectedPreviewFromCacheLocked()
		return handledOutcome(true, 15*time.Millisecond)

	case "btn.ai_locate":
		if event.Value != "" {
			u.customModelPath = strings.TrimSpace(event.Value)
			u.persistPluginSettingLocked("ai_model_path", u.customModelPath, session)
			u.refreshAIStatusLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)

	case "btn.ai_locate_runtime":
		if event.Value != "" {
			u.customRTPath = strings.TrimSpace(event.Value)
			u.persistPluginSettingLocked("onnx_runtime_path", u.customRTPath, session)
			u.refreshAIStatusLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(true, -1)

	case "btn.ai_download":
		if !u.downloadingAI && !u.downloadingInpaint {
			dlCtx, dlCancel := context.WithCancel(u.sessionCtx)
			u.downloadingAI = true
			u.downloadCancel = dlCancel
			u.progressDone = 0
			u.progressTotal = 100
			u.progressMsg = u.t("bg.ai_downloading")
			u.mu.Unlock()
			_ = u.renderSession(session)
			u.wg.Add(1)
			go u.runDownloadAIModel(dlCtx, session)
			return eventOutcome{handled: true, alreadyHandled: true}
		}
		return handledOutcome(true, -1)
	}

	if strings.HasPrefix(event.Node, "bg.key_swatch.") {
		hex := "#" + strings.TrimPrefix(event.Node, "bg.key_swatch.")
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgKeyHex = strings.ToUpper(hex)
			u.bgColorErr = ""
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(false, -1)
	}

	if strings.HasPrefix(event.Node, "bg.swatch.") {
		hex := "#" + strings.TrimPrefix(event.Node, "bg.swatch.")
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgColorHex = strings.ToUpper(hex)
			u.bgColorErr = ""
			u.syncSelectedPreviewFromCacheLocked()
			return handledOutcome(true, 15*time.Millisecond)
		}
		return handledOutcome(false, -1)
	}

	if strings.HasPrefix(event.Node, "ai.model_del.") {
		idxStr := strings.TrimPrefix(event.Node, "ai.model_del.")
		if idx, err := strconv.Atoi(idxStr); err == nil {
			models := imgproc.ListInstalledAIModels(u.sharedToolsDir, u.dataDir, u.customModelPath, u.customInpaintModelPath, u.customRTPath)
			if idx >= 0 && idx < len(models) {
				if derr := imgproc.DeleteAIModelFile(models[idx].Path); derr != nil {
					if session != nil {
						session.Logger().Warn("failed to delete AI model file", "component", "liveui", "err", pluginapi.RedactString(derr.Error()))
					}
				} else {
					if imgproc.CaseFoldPath(models[idx].Path) == imgproc.CaseFoldPath(u.customModelPath) {
						u.customModelPath = ""
					}
					if imgproc.CaseFoldPath(models[idx].Path) == imgproc.CaseFoldPath(u.customInpaintModelPath) {
						u.customInpaintModelPath = ""
					}
					if imgproc.CaseFoldPath(models[idx].Path) == imgproc.CaseFoldPath(u.customRTPath) {
						u.customRTPath = ""
					}
					u.refreshAIStatusLocked()
					u.refreshInpaintAIStatusLocked()
					u.statusMsg = u.t("bg.model_deleted", models[idx].Name)
					return handledOutcome(true, 15*time.Millisecond)
				}
			}
		}
		return handledOutcome(false, -1)
	}

	return eventOutcome{}
}

func (u *LiveUI) sampleOriginalColorAtLocked(nx, ny float64) (string, bool) {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		return "", false
	}
	img, ok := u.previewLRU.Get(u.items[u.selectedIdx].Path)
	if !ok || img == nil {
		return "", false
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return "", false
	}
	px := b.Min.X + clampInt(int(math.Round(nx*float64(b.Dx()-1))), 0, b.Dx()-1)
	py := b.Min.Y + clampInt(int(math.Round(ny*float64(b.Dy()-1))), 0, b.Dy()-1)
	c := color.NRGBAModel.Convert(img.At(px, py)).(color.NRGBA)
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B), true
}

func (u *LiveUI) formatAIDownloadError(err error) string {
	switch {
	case errors.Is(err, imgproc.ErrChecksumMismatch):
		return u.t("bg.ai_download_err_checksum")
	case errors.Is(err, imgproc.ErrInvalidOutputDir):
		return u.t("bg.ai_download_err_dir")
	case errors.Is(err, imgproc.ErrUnsupportedFormat):
		return u.t("bg.ai_download_err_format")
	default:
		return u.t("bg.ai_download_err_network")
	}
}

func (u *LiveUI) runDownloadAIModel(ctx context.Context, session *pluginapi.UISession) {
	defer u.wg.Done()
	u.mu.Lock()
	sharedDir := u.sharedToolsDir
	if sharedDir == "" && session != nil {
		sharedDir = session.SharedToolsDir()
	}
	dataDir := u.dataDir
	customModel := u.customModelPath
	customRT := u.customRTPath
	u.mu.Unlock()

	modelPath, rtPath, err := imgproc.FetchAIModelAndRuntimePaths(
		ctx,
		sharedDir,
		dataDir,
		customModel,
		customRT,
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
	u.downloadingAI = false
	if !u.downloadingInpaint {
		u.downloadCancel = nil
	}
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			u.errorMsg = u.formatAIDownloadError(err)
			if session != nil {
				session.Logger().Error("ai model download failed", "component", "liveui", "error", pluginapi.RedactString(err.Error()))
			}
		} else if session != nil {
			session.Logger().Info("ai model download canceled", "component", "liveui")
		}
		u.progressMsg = ""
	} else {
		u.customModelPath = modelPath
		u.customRTPath = rtPath
		u.refreshAIStatusLocked()
		u.statusMsg = u.t("bg.ai_ready")
		u.progressMsg = ""
		if session != nil {
			session.Logger().Info("ai model download completed", "component", "liveui")
		}
		if len(u.items) > 0 {
			u.schedulePreviewLocked(0, session)
		}
	}
	u.mu.Unlock()
	u.renderThrottled(session, true)
}
