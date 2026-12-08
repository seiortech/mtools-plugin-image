package imgui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) startPromptEditLocked(p imgproc.AIModelProfile, it *imgproc.ImageItem, session *pluginapi.UISession) {
	u.promptJobSeq++
	jobID := u.promptJobSeq
	pCtx, pCancel := context.WithCancel(u.sessionCtx)
	u.promptRunning = true
	u.promptJobID = jobID
	u.promptCancel = pCancel
	u.promptErr = ""
	u.promptProgressDone = 0
	u.promptProgressTotal = 100
	u.promptProgressMsg = u.t("prompt.starting")

	var strokes []imgproc.MaskStroke
	if u.promptMaskMode && len(u.pendingPromptMaskStrokes) > 0 {
		strokes = make([]imgproc.MaskStroke, len(u.pendingPromptMaskStrokes))
		for i, st := range u.pendingPromptMaskStrokes {
			cp := st
			cp.Points = append([]imgproc.PointNorm(nil), st.Points...)
			strokes[i] = cp
		}
	}

	itemCopy := *it
	itemCopy.Edits = it.Edits.Clone()
	promptText := strings.TrimSpace(u.promptText)
	negText := strings.TrimSpace(u.promptNegText)
	strength := float64(u.promptStrength) / 100.0
	featherPx := u.promptFeatherPx
	steps := u.promptSteps
	autoFill := u.editAutoFillLoops
	sdCLI := u.customSDCLIPath
	sharedDir := u.sharedToolsDir
	dataDir := u.dataDir
	inpaintSpec := imgproc.InpaintAISpec{
		ModelPath:      u.customInpaintModelPath,
		RuntimePath:    u.customRTPath,
		DataDir:        u.dataDir,
		SharedToolsDir: u.sharedToolsDir,
	}
	var assetsDir string
	if session != nil {
		assetsDir = session.AssetsDir()
	}

	u.wg.Add(1)
	go u.runPromptEditJob(pCtx, jobID, p, itemCopy, strokes, autoFill, featherPx, promptText, negText, strength, steps, sdCLI, sharedDir, dataDir, assetsDir, inpaintSpec, session)
}

func (u *LiveUI) runPromptEditJob(
	ctx context.Context,
	jobID uint64,
	profile imgproc.AIModelProfile,
	item imgproc.ImageItem,
	strokes []imgproc.MaskStroke,
	autoFill bool,
	featherPx int,
	promptText, negText string,
	strength float64,
	steps int,
	sdCLI, sharedDir, dataDir, assetsDir string,
	inpaintSpec imgproc.InpaintAISpec,
	session *pluginapi.UISession,
) {
	defer u.wg.Done()
	if session != nil {
		session.Logger().Info("ai prompt edit started", "component", "ai_prompt", "mode", profile.Mode, "provider", string(profile.Provider), "model", profile.Model, "masked", len(strokes) > 0)
	}

	var resultPath string
	var runErr error

	srcImg, _, err := imgproc.DecodeImage(item.Path, 0, 0)
	if err != nil {
		runErr = err
	} else {
		workImg := imgproc.ApplyRotateCropResize(srcImg, item.Crop, item.RotateDeg, item.FlipH, imgproc.ResizeSpec{Mode: imgproc.ResizeNone})
		baseNRGBA, aerr := imgproc.ApplyEditStack(ctx, workImg, item.Edits, inpaintSpec)
		if aerr != nil {
			runErr = aerr
		} else {
			var mask []uint8
			if len(strokes) > 0 {
				bw, bh := baseNRGBA.Bounds().Dx(), baseNRGBA.Bounds().Dy()
				mask = imgproc.BuildMaskFromStrokes(bw, bh, strokes, autoFill, 2)
			}
			res, perr := imgproc.RunPromptEdit(ctx, imgproc.PromptEditRequest{
				Profile:        profile,
				Source:         baseNRGBA,
				Mask:           mask,
				FeatherPx:      featherPx,
				Prompt:         promptText,
				NegativePrompt: negText,
				Strength:       strength,
				Steps:          steps,
				Seed:           time.Now().Unix() & 0x7fffffff,
				SDCLIPath:      sdCLI,
				SharedToolsDir: sharedDir,
				DataDir:        dataDir,
			}, func(done, total float64, msg string) {
				u.mu.Lock()
				if u.promptJobID == jobID {
					u.promptProgressDone = int(done)
					u.promptProgressTotal = max(int(total), 1)
					u.promptProgressMsg = msg
				}
				u.mu.Unlock()
				u.renderThrottled(session, false)
			})
			if perr != nil {
				runErr = perr
			} else {
				composited := imgproc.CompositePromptResult(baseNRGBA, res.Image, mask, featherPx)
				resultDir := assetsDir
				if resultDir == "" {
					resultDir = os.TempDir()
				}
				aiDir := filepath.Join(resultDir, "ai_results")
				_ = os.MkdirAll(aiDir, 0o755)
				fileName := fmt.Sprintf("prompt_%d.png", jobID)
				fullPath := filepath.Join(aiDir, fileName)
				if pngBytes, eerr := imgproc.EncodeFastPNG(composited); eerr != nil {
					runErr = eerr
				} else if werr := writeAssetAtomic(aiDir, fileName, pngBytes); werr != nil {
					runErr = werr
				} else {
					resultPath = fullPath
				}
			}
		}
	}

	u.mu.Lock()
	if u.promptJobID != jobID {
		u.mu.Unlock()
		if resultPath != "" {
			_ = os.Remove(resultPath)
		}
		return
	}
	u.promptRunning = false
	u.promptCancel = nil
	u.promptProgressMsg = ""

	var schedulePreview bool
	if runErr != nil {
		if resultPath != "" {
			_ = os.Remove(resultPath)
		}
		if errors.Is(runErr, context.Canceled) {
			u.statusMsg = u.t("status.canceled")
			if session != nil {
				session.Logger().Info("ai prompt edit canceled", "component", "ai_prompt")
			}
		} else {
			u.promptErr = mapImgprocError(u, runErr)
			if session != nil {
				session.Logger().Error("ai prompt edit failed", "component", "ai_prompt", "error", pluginapi.RedactString(runErr.Error()))
			}
		}
	} else {
		if u.promptResultFiles == nil {
			u.promptResultFiles = make(map[string]struct{})
		}
		u.promptResultFiles[resultPath] = struct{}{}
		if cur := u.currentItemLocked(); cur != nil && cur.Path == item.Path {
			lbl := promptText
			if len(lbl) > 22 {
				lbl = lbl[:19] + "..."
			}
			cur.Edits.Push(imgproc.EditOp{
				ID:    u.nextEditOpIDLocked(),
				Kind:  imgproc.EditOpAIPrompt,
				Label: "AI: " + lbl,
				AIPrompt: &imgproc.AIPromptOp{
					Prompt:         promptText,
					NegativePrompt: negText,
					ProfileID:      profile.ID,
					Provider:       string(profile.Provider),
					Model:          profile.Model,
					Strength:       strength,
					Strokes:        strokes,
					AutoFillLoops:  autoFill,
					FeatherPx:      featherPx,
					ResultPath:     resultPath,
				},
			})
			u.pendingPromptMaskStrokes = nil
			u.statusMsg = u.t("prompt.done")
			schedulePreview = true
			if session != nil {
				session.Logger().Info("ai prompt edit applied", "component", "ai_prompt", "model", profile.Model)
			}
		}
	}
	if schedulePreview && session != nil {
		u.schedulePreviewLocked(0, session)
	}
	u.mu.Unlock()
	u.renderThrottled(session, true)
}

func (u *LiveUI) startLocalPromptDownloadLocked(p imgproc.AIModelProfile, session *pluginapi.UISession) {
	dlCtx, dlCancel := context.WithCancel(u.sessionCtx)
	u.promptDownloading = true
	u.promptDownloadCancel = dlCancel
	u.promptErr = ""
	u.promptProgressDone = 0
	u.promptProgressTotal = 100
	u.promptProgressMsg = u.t("prompt.downloading_local")
	if session != nil {
		session.Logger().Info("local prompt download started", "component", "ai_prompt", "profile", p.ID)
	}

	sharedDir := u.sharedToolsDir
	if sharedDir == "" && session != nil {
		sharedDir = session.SharedToolsDir()
	}
	dataDir := u.dataDir
	customSD := u.customSDCLIPath

	u.wg.Add(1)
	go func() {
		defer u.wg.Done()
		targetRoot := sharedDir
		if targetRoot == "" {
			targetRoot = dataDir
		}
		modelsDir := filepath.Join(targetRoot, "models")
		var dlErr error

		if imgproc.ResolveSDCLIEngine(sharedDir, dataDir, customSD) == "" {
			_, dlErr = imgproc.FetchSDCLIEngine(dlCtx, modelsDir, imgproc.ModelFetcherConfig{}, func(done, total float64, msg string) {
				u.mu.Lock()
				u.promptProgressDone = int(done * 0.2)
				u.promptProgressTotal = 100
				u.promptProgressMsg = msg
				u.mu.Unlock()
				u.renderThrottled(session, false)
			})
		}
		if dlErr == nil {
			if _, ok := imgproc.ResolveLocalPromptModelFiles(sharedDir, dataDir, p); !ok && p.BuiltIn {
				dlErr = imgproc.FetchLocalPromptModel(dlCtx, targetRoot, p, imgproc.ModelFetcherConfig{}, func(done, total float64, msg string) {
					u.mu.Lock()
					u.promptProgressDone = int(20 + done*0.8)
					u.promptProgressTotal = 100
					u.promptProgressMsg = msg
					u.mu.Unlock()
					u.renderThrottled(session, false)
				})
			}
		}

		u.mu.Lock()
		u.promptDownloading = false
		u.promptDownloadCancel = nil
		u.promptProgressMsg = ""
		if dlErr != nil {
			if errors.Is(dlErr, context.Canceled) {
				u.statusMsg = u.t("status.canceled")
				if session != nil {
					session.Logger().Info("local prompt download canceled", "component", "ai_prompt", "profile", p.ID)
				}
			} else {
				u.promptErr = mapImgprocError(u, dlErr)
				if session != nil {
					session.Logger().Error("local prompt download failed", "component", "ai_prompt", "error", pluginapi.RedactString(dlErr.Error()))
				}
			}
		} else {
			u.refreshLocalPromptStatusLocked()
			u.statusMsg = u.t("prompt.local_ready")
			if session != nil {
				session.Logger().Info("local prompt download completed", "component", "ai_prompt", "profile", p.ID)
			}
		}
		u.mu.Unlock()
		u.renderThrottled(session, true)
	}()
}
