package imgui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

type batchOutcome struct {
	Status     string // "done", "skipped", "failed"
	OutputPath string
	SavedBytes int64
	ErrText    string
}

func (u *LiveUI) handleBatchEventLocked(event pluginapi.UIEvent, session *pluginapi.UISession) eventOutcome {
	switch event.Node {
	case "input.outdir":
		u.outDir = imgproc.ExpandHomePath(strings.TrimSpace(event.Value))
		u.outDirDirty = true
		return handledOutcome(true, -1)

	case "btn.cancel":
		if u.cancelJob != nil {
			u.cancelJob()
		}
		return handledOutcome(true, -1)

	case "btn.run":
		if !u.running && len(u.items) > 0 {
			spec := u.buildBatchSpecLocked()
			jobCtx, cancel := context.WithCancel(u.sessionCtx)
			u.running = true
			u.cancelJob = cancel
			u.progressDone = 0
			u.progressTotal = len(spec.Items)
			u.progressMsg = u.t("action.running")
			u.lastProgressRender = time.Time{}
			u.statusMsg = ""
			u.errorMsg = ""
			if session != nil {
				session.Logger().Info("batch job started", "component", "liveui", "mode", spec.Mode, "files", len(spec.Items))
			}
			u.mu.Unlock()
			_ = u.renderSession(session)
			u.wg.Add(1)
			go u.runBatchJob(jobCtx, spec, session)
			return eventOutcome{handled: true, alreadyHandled: true}
		}
		return handledOutcome(true, -1)
	}
	return eventOutcome{}
}

func (u *LiveUI) buildBatchSpecLocked() imgproc.BatchSpec {
	itemsCopy := make([]imgproc.ImageItem, len(u.items))
	for i := range u.items {
		itemsCopy[i] = u.items[i]
		itemsCopy[i].Edits = u.items[i].Edits.Clone()
	}

	outDir := imgproc.ExpandHomePath(u.outDir)
	if outDir == "" && len(itemsCopy) > 0 {
		outDir = filepath.Join(filepath.Dir(itemsCopy[0].Path), "mtools-image-out")
	}

	kr, kg, kb := uint8(255), uint8(255), uint8(255)
	if c, err := imgproc.ParseHexColor(u.bgKeyHex); err == nil {
		kr, kg, kb = c.R, c.G, c.B
	}

	spec := imgproc.BatchSpec{
		Mode:        u.activeTab,
		Items:       itemsCopy,
		Quality:     u.quality,
		AutoOrient:  u.autoOrient,
		PreserveICC: u.preserveICC,
		OutDir:      outDir,
		Suffix:      u.suffix,
		ApplyEdits:  u.applyEditsToExport,
		BGRemove: imgproc.BGRemoveSpec{
			Mode:               u.bgMode,
			Tolerance:          u.bgTolerance,
			Feather:            u.bgFeather,
			KeyR:               kr,
			KeyG:               kg,
			KeyB:               kb,
			BgFill:             u.bgFill,
			BgColorHex:         u.bgColorHex,
			BgGradHex2:         u.bgGradHex2,
			BgGradAngle:        u.bgGradAngle,
			BgImagePath:        u.bgImagePath,
			BgImageBlur:        float64(u.bgImageBlur),
			DecontaminateEdges: u.bgDecontaminate,
			EdgeShift:          u.bgEdgeShift,
			ModelPath:          u.customModelPath,
			RuntimePath:        u.customRTPath,
			DataDir:            u.dataDir,
			SharedToolsDir:     u.sharedToolsDir,
		},
		EditAI: imgproc.InpaintAISpec{
			ModelPath:      u.customInpaintModelPath,
			RuntimePath:    u.customRTPath,
			DataDir:        u.dataDir,
			SharedToolsDir: u.sharedToolsDir,
		},
	}

	switch u.activeTab {
	case "compress":
		targetFmt := u.targetFormat
		if u.compressMode == "compress_only" {
			targetFmt = imgproc.FormatOriginal
		}
		var maxBytes int64
		switch u.maxSizePreset {
		case "500kb":
			maxBytes = 500 * 1024
		case "1mb":
			maxBytes = 1024 * 1024
		case "2mb":
			maxBytes = 2 * 1024 * 1024
		case "5mb":
			maxBytes = 5 * 1024 * 1024
		}
		spec.TargetFormat = targetFmt
		spec.TargetMaxBytes = maxBytes
		spec.AutoDownscale = u.autoDownscale
		spec.SkipIfLarger = u.skipIfLarger
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}

	case "resize_crop":
		rw, _ := strconv.Atoi(u.resizeW)
		rh, _ := strconv.Atoi(u.resizeH)
		rp, _ := strconv.ParseFloat(u.resizePct, 64)
		spec.TargetFormat = imgproc.FormatOriginal
		spec.Resize = imgproc.ResizeSpec{
			Mode:       u.resizeMode,
			Width:      rw,
			Height:     rh,
			Percent:    rp,
			KeepAspect: true,
		}

	case "strip_exif":
		spec.TargetFormat = imgproc.FormatOriginal
		spec.StripMetadata = true
		spec.LosslessStrip = u.losslessStrip
		spec.Overwrite = u.overwrite
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}

	case "remove_bg":
		spec.TargetFormat = imgproc.FormatOriginal
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}

	case "edit":
		spec.TargetFormat = imgproc.FormatOriginal
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}

	default:
		spec.TargetFormat = imgproc.FormatOriginal
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}
	}

	return spec
}

func (u *LiveUI) runBatchJob(ctx context.Context, spec imgproc.BatchSpec, session *pluginapi.UISession) {
	defer u.wg.Done()
	res, err := imgproc.ProcessBatch(ctx, spec, func(done, total int, msg string) {
		u.mu.Lock()
		u.progressDone = done
		u.progressTotal = total
		u.progressMsg = msg
		u.mu.Unlock()
		u.renderThrottled(session, false)
	})

	var savedBytes int64
	if err == nil && res.TotalInputBytes > res.TotalOutputBytes && res.TotalOutputBytes > 0 {
		savedBytes = res.TotalInputBytes - res.TotalOutputBytes
	}

	summaryText := ""
	if err == nil {
		if savedBytes > 0 {
			summaryText = fmt.Sprintf("Processed %d image(s) • saved %s", res.Succeeded, humanBytes(savedBytes))
		} else {
			summaryText = fmt.Sprintf("Processed %d image(s)", res.Succeeded)
		}
		if res.Skipped > 0 {
			summaryText += fmt.Sprintf(" • %d skipped", res.Skipped)
		}
		if res.Failed > 0 {
			summaryText += fmt.Sprintf(" • %d failed", res.Failed)
		}
	}

	// Re-probe overwritten files OFF u.mu so UI thread / events never stall on disk I/O.
	var reprobed map[string]imgproc.ImageItem
	if err == nil && spec.Overwrite && len(spec.Items) > 0 {
		reprobed = make(map[string]imgproc.ImageItem, len(spec.Items))
		for _, it := range spec.Items {
			if ctx.Err() != nil {
				break
			}
			if probed, perr := imgproc.ProbeFile(it.Path); perr == nil {
				reprobed[it.Path] = probed
			}
		}
	}

	u.mu.Lock()
	u.running = false
	u.cancelJob = nil
	needReload := false
	var assetsDir string
	if session != nil {
		assetsDir = session.AssetsDir()
	}
	var toRemove []string
	var histErr error

	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, job.ErrCanceled) {
			u.statusMsg = u.t("status.canceled")
			if session != nil {
				session.Logger().Info("batch job canceled", "component", "liveui", "mode", spec.Mode)
			}
		} else {
			u.errorMsg = mapImgprocError(u, err)
			if session != nil {
				session.Logger().Error("batch job failed", "component", "liveui", "mode", spec.Mode, "error", pluginapi.RedactString(err.Error()))
			}
		}
	} else {
		u.statusMsg = summaryText
		if u.itemOutcomes == nil {
			u.itemOutcomes = make(map[string]batchOutcome, len(res.Results))
		}
		var firstOut string
		var outputs []string
		for _, it := range res.Results {
			switch {
			case it.Err != nil:
				u.itemOutcomes[imgproc.CaseFoldPath(it.InputPath)] = batchOutcome{
					Status:  "failed",
					ErrText: mapImgprocError(u, it.Err),
				}
			case it.Skipped:
				u.itemOutcomes[imgproc.CaseFoldPath(it.InputPath)] = batchOutcome{
					Status:     "skipped",
					OutputPath: it.OutputPath,
				}
			default:
				var itemSaved int64
				if it.InputBytes > it.OutputBytes && it.OutputBytes > 0 {
					itemSaved = it.InputBytes - it.OutputBytes
				}
				u.itemOutcomes[imgproc.CaseFoldPath(it.InputPath)] = batchOutcome{
					Status:     "done",
					OutputPath: it.OutputPath,
					SavedBytes: itemSaved,
				}
				if it.OutputPath != "" {
					outputs = append(outputs, it.OutputPath)
					if firstOut == "" {
						firstOut = it.OutputPath
					}
				}
			}
		}
		if safeOut, ok := pluginapi.SafeShellPath(firstOut); ok {
			u.lastOutPath = safeOut
		} else {
			u.lastOutPath = ""
		}
		hist := u.history
		if hist != nil && len(outputs) > 0 {
			u.historySeq++
			seq := u.historySeq
			histOutDir := spec.OutDir
			if firstOut != "" {
				histOutDir = filepath.Dir(firstOut)
			}
			title := filepath.Base(firstOut)
			if len(outputs) > 1 {
				title = fmt.Sprintf("%s (+%d)", title, len(outputs)-1)
			}
			if title == "" || title == "." {
				title = spec.Mode
			}
			var meta map[string]string
			if savedBytes > 0 {
				meta = map[string]string{"saved_bytes": fmt.Sprintf("%d", savedBytes)}
			}
			histErr = hist.Add(imgproc.HistoryItem{
				ID:          fmt.Sprintf("img-%d-%d", time.Now().UnixNano(), seq),
				Operation:   spec.Mode,
				Title:       title,
				Summary:     pluginapi.RedactString(summaryText),
				OutputFile:  firstOut,
				OutputDir:   histOutDir,
				Outputs:     outputs,
				FileCount:   len(outputs),
				Status:      "done",
				CompletedAt: time.Now().UTC(),
				Meta:        meta,
			})
			u.historyItems = hist.All()
		}
		if session != nil {
			session.Logger().Info("batch job completed", "component", "liveui", "mode", spec.Mode, "files", len(spec.Items), "outputs", len(outputs), "failed", res.Failed, "skipped", res.Skipped, "saved_bytes", savedBytes)
			if histErr != nil {
				session.Logger().Warn("failed to record history item", "component", "liveui", "error", pluginapi.RedactString(histErr.Error()))
			}
		}
		if spec.Overwrite && len(reprobed) > 0 {
			for i := range u.items {
				p := u.items[i].Path
				if probed, ok := reprobed[p]; ok {
					probed.Crop = u.items[i].Crop
					probed.RotateDeg = u.items[i].RotateDeg
					probed.FlipH = u.items[i].FlipH
					probed.Edits = u.items[i].Edits
					u.items[i] = probed
					u.previewLRU.Delete(p)
					if f := u.beforeAssets.Delete(p); f != "" {
						toRemove = append(toRemove, f)
					}
					if f := u.thumbAssets.Delete(p); f != "" {
						toRemove = append(toRemove, f)
					}
				}
			}
			u.syncSelectedPreviewFromCacheLocked()
			needReload = true
		}
	}
	if needReload && len(u.items) > 0 && !u.closed {
		u.scheduleThumbsLocked(session)
		u.schedulePreviewLocked(0, session)
	}
	u.mu.Unlock()

	removeAssetFiles(assetsDir, toRemove)
	u.renderThrottled(session, true)
}
