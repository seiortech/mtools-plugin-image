package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/imgui"
	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

type imageServer struct {
	dataDir string
}

func resolveInputFiles(inputs map[string][]string) []string {
	if files := inputs["input_files"]; len(files) > 0 {
		return files
	}
	return inputs["files"]
}

func resolvePluginDataDir(fallback string, settings map[string]string) string {
	if settings != nil {
		if pd := strings.TrimSpace(settings[pluginapi.SettingPluginDataDir]); pd != "" {
			return pd
		}
	}
	return fallback
}

func resolveDownloadDir(inputs map[string][]string, sharedDir, dataDir string) string {
	if outDir := firstInput(inputs, "output_dir"); outDir != "" && outDir != "~/Downloads" {
		return imgproc.ExpandHomePath(outDir)
	}
	if sharedDir != "" {
		return filepath.Join(sharedDir, "models")
	}
	return filepath.Join(dataDir, "models")
}

func (s *imageServer) Inspect(ctx context.Context, params pluginapi.InspectParams) (pluginapi.InspectResult, error) {
	logger := pluginapi.LoggerFromContext(ctx)
	dataDir := resolvePluginDataDir(s.dataDir, params.Settings)
	modelPath, rtPath := imgproc.ResolveAIModelComponentsIn(
		params.SharedToolsDir(),
		dataDir,
		params.Settings["ai_model_path"],
		params.Settings["onnx_runtime_path"],
	)
	helper := pluginapi.HelperStatus{
		Found:   modelPath != "" && rtPath != "",
		Path:    modelPath,
		Message: "Pure-Go background removal ready; AI U2-Net ONNX model and ONNX Runtime not installed.",
	}
	switch {
	case modelPath != "" && rtPath != "":
		helper.Message = fmt.Sprintf("AI Model (%s) + Runtime (%s) ready.", filepath.Base(modelPath), filepath.Base(rtPath))
	case modelPath != "":
		helper.Message = fmt.Sprintf("AI Model (%s) found; ONNX Runtime library not installed.", filepath.Base(modelPath))
	case rtPath != "":
		helper.Path = rtPath
		helper.Message = fmt.Sprintf("ONNX Runtime (%s) found; AI Model (u2netp.onnx) not installed.", filepath.Base(rtPath))
	}

	inpaintModelPath, _ := imgproc.ResolveInpaintModelComponentsIn(
		params.SharedToolsDir(),
		dataDir,
		params.Settings["inpaint_model_path"],
		params.Settings["onnx_runtime_path"],
	)
	inpaintHelper := pluginapi.HelperStatus{
		Found:   inpaintModelPath != "" && rtPath != "",
		Path:    inpaintModelPath,
		Message: "Pure-Go object removal ready; AI Inpaint ONNX model and ONNX Runtime not installed.",
	}
	switch {
	case inpaintModelPath != "" && rtPath != "":
		inpaintHelper.Message = fmt.Sprintf("AI Inpaint (%s) + Runtime (%s) ready.", filepath.Base(inpaintModelPath), filepath.Base(rtPath))
	case inpaintModelPath != "":
		inpaintHelper.Message = fmt.Sprintf("AI Inpaint (%s) found; ONNX Runtime library not installed.", filepath.Base(inpaintModelPath))
	case rtPath != "":
		inpaintHelper.Path = rtPath
		inpaintHelper.Message = fmt.Sprintf("ONNX Runtime (%s) found; AI Inpaint model not installed.", filepath.Base(rtPath))
	}

	sdPath := imgproc.ResolveSDCLIEngine(params.SharedToolsDir(), dataDir, params.Settings["sd_cli_path"])
	sdHelper := pluginapi.HelperStatus{
		Found:   sdPath != "",
		Path:    sdPath,
		Message: "Optional local offline AI Prompt engine (sd-cli) not installed.",
	}
	if sdPath != "" {
		sdHelper.Message = fmt.Sprintf("Local AI Prompt engine (%s) ready.", filepath.Base(sdPath))
	}

	helpers := map[string]pluginapi.HelperStatus{
		"u2net":   helper,
		"inpaint": inpaintHelper,
		"sdcpp":   sdHelper,
	}
	if !helper.Found || !inpaintHelper.Found || !sdHelper.Found {
		logger.Debug("inspect helper status", "component", "runner", "u2net_ready", helper.Found, "inpaint_ready", inpaintHelper.Found, "sdcpp_ready", sdHelper.Found)
	}

	if files := resolveInputFiles(params.Inputs); len(files) > 0 {
		var metaLines []string
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return pluginapi.InspectResult{}, err
			}
			item, err := imgproc.ProbeFile(f)
			if err != nil {
				logger.Warn("inspect probe failed", "component", "runner", "file", filepath.Base(f), "error", pluginapi.RedactString(err.Error()))
				metaLines = append(metaLines, fmt.Sprintf("%s: error (%s)", filepath.Base(f), pluginapi.RedactString(err.Error())))
				continue
			}
			risk := "Clean"
			if item.Meta.HasPrivacyRisk() {
				risk = fmt.Sprintf("EXIF=%v GPS=%v XMP=%v", item.Meta.HasEXIF, item.Meta.HasGPS, item.Meta.HasXMP)
			}
			metaLines = append(metaLines, fmt.Sprintf("%s (%dx%d, %s): %s", item.Name, item.Width, item.Height, item.Format, risk))
		}
		return pluginapi.InspectResult{
			Preview: &pluginapi.InspectPreview{
				Title: fmt.Sprintf("%d image(s) selected", len(files)),
				Meta:  metaLines,
			},
			HelperStatus: helpers,
		}, nil
	}

	return pluginapi.InspectResult{
		HelperStatus: helpers,
		Logs:         []string{helper.Message, inpaintHelper.Message, sdHelper.Message},
	}, nil
}

func (s *imageServer) Run(ctx context.Context, params pluginapi.RunParams, emit func(pluginapi.Progress) error) (pluginapi.RunResult, error) {
	logger := pluginapi.LoggerFromContext(ctx)
	dataDir := resolvePluginDataDir(s.dataDir, params.Settings)
	switch params.Action {
	case "fetch_ai_model":
		logger.Info("fetching AI model", "component", "runner", "action", params.Action)
		_ = emit(pluginapi.Progress{
			JobID:   params.JobID,
			Done:    5,
			Total:   100,
			Unit:    "%",
			Message: "Downloading u2netp.onnx (~4.7 MB)...",
		})
		targetDir := resolveDownloadDir(params.Inputs, params.SharedToolsDir(), dataDir)
		modelPath, err := imgproc.FetchAIModel(ctx, targetDir, imgproc.ModelFetcherConfig{}, func(done, total float64, stage string) {
			pct := 50.0
			if total > 0 {
				pct = done / total * 100
			}
			_ = emit(pluginapi.Progress{
				JobID:   params.JobID,
				Done:    pct,
				Total:   100,
				Unit:    "%",
				Message: stage,
			})
		})
		if err != nil {
			logger.Error("AI model fetch failed", "component", "runner", "error", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		logger.Info("AI model ready", "component", "runner", "model", filepath.Base(modelPath))
		return pluginapi.RunResult{
			JobID:   params.JobID,
			Outputs: []string{modelPath},
			Summary: "AI model installed at " + modelPath,
		}, nil

	case "fetch_onnxruntime_lib", "fetch_onnx_runtime":
		logger.Info("fetching ONNX Runtime", "component", "runner", "action", params.Action)
		_ = emit(pluginapi.Progress{
			JobID:   params.JobID,
			Done:    5,
			Total:   100,
			Unit:    "%",
			Message: "Downloading ONNX Runtime...",
		})
		targetDir := resolveDownloadDir(params.Inputs, params.SharedToolsDir(), dataDir)
		rtPath, err := imgproc.FetchONNXRuntime(ctx, targetDir, imgproc.ModelFetcherConfig{}, func(done, total float64, stage string) {
			pct := 50.0
			if total > 0 {
				pct = done / total * 100
			}
			_ = emit(pluginapi.Progress{
				JobID:   params.JobID,
				Done:    pct,
				Total:   100,
				Unit:    "%",
				Message: stage,
			})
		})
		if err != nil {
			logger.Error("ONNX Runtime fetch failed", "component", "runner", "error", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		logger.Info("ONNX Runtime ready", "component", "runner", "runtime", filepath.Base(rtPath))
		return pluginapi.RunResult{
			JobID:   params.JobID,
			Outputs: []string{rtPath},
			Summary: "ONNX Runtime installed at " + rtPath,
		}, nil

	case "fetch_sd_cli":
		logger.Info("fetching sd-cli engine", "component", "runner", "action", params.Action)
		targetDir := resolveDownloadDir(params.Inputs, params.SharedToolsDir(), dataDir)
		sdPath, err := imgproc.FetchSDCLIEngine(ctx, targetDir, imgproc.ModelFetcherConfig{}, func(done, total float64, stage string) {
			pct := 50.0
			if total > 0 {
				pct = (done / total) * 100
			}
			_ = emit(pluginapi.Progress{
				JobID:   params.JobID,
				Done:    pct,
				Total:   100,
				Unit:    "%",
				Message: stage,
			})
		})
		if err != nil {
			logger.Error("sd-cli fetch failed", "component", "runner", "error", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		logger.Info("sd-cli fetch completed", "component", "runner", "file", filepath.Base(sdPath))
		return pluginapi.RunResult{
			JobID:   params.JobID,
			Outputs: []string{sdPath},
			Summary: "sd-cli installed at " + sdPath,
		}, nil

	case "fetch_inpaint_model", "fetch_inpaint_model_lama":
		variant := imgproc.InpaintPresetMIGAN
		if params.Action == "fetch_inpaint_model_lama" {
			variant = imgproc.InpaintPresetLaMa
		}
		logger.Info("fetching inpaint model", "component", "runner", "variant", string(variant))
		_ = emit(pluginapi.Progress{
			JobID:   params.JobID,
			Done:    0,
			Total:   100,
			Unit:    "%",
			Message: "Preparing AI Inpaint model download...",
		})
		targetDir := resolveDownloadDir(params.Inputs, params.SharedToolsDir(), dataDir)
		_, rtPath := imgproc.ResolveInpaintModelComponentsIn(
			params.SharedToolsDir(),
			dataDir,
			"",
			strings.TrimSpace(params.Settings["onnx_runtime_path"]),
		)
		base := 0.0
		span := 100.0
		if rtPath == "" {
			var err error
			rtPath, err = imgproc.FetchONNXRuntime(ctx, targetDir, imgproc.ModelFetcherConfig{}, func(done, total float64, stage string) {
				pct := 0.0
				if total > 0 {
					pct = (done / total) * 40.0
				}
				_ = emit(pluginapi.Progress{
					JobID:   params.JobID,
					Done:    pct,
					Total:   100,
					Unit:    "%",
					Message: stage,
				})
			})
			if err != nil {
				logger.Error("ONNX Runtime fetch failed for inpaint model", "component", "runner", "variant", string(variant), "error", pluginapi.RedactString(err.Error()))
				return pluginapi.RunResult{JobID: params.JobID}, err
			}
			base = 40.0
			span = 60.0
		}
		modelPath, err := imgproc.FetchInpaintModel(ctx, targetDir, variant, imgproc.ModelFetcherConfig{}, func(done, total float64, stage string) {
			pct := base
			if total > 0 {
				pct = base + (done/total)*span
			}
			_ = emit(pluginapi.Progress{
				JobID:   params.JobID,
				Done:    pct,
				Total:   100,
				Unit:    "%",
				Message: stage,
			})
		})
		if err != nil {
			logger.Error("inpaint model fetch failed", "component", "runner", "variant", string(variant), "error", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		logger.Info("inpaint model ready", "component", "runner", "variant", string(variant), "model", filepath.Base(modelPath))
		outputs := []string{modelPath}
		if rtPath != "" {
			outputs = append(outputs, rtPath)
		}
		return pluginapi.RunResult{
			JobID:   params.JobID,
			Outputs: outputs,
			Summary: "AI Inpaint model ready at " + modelPath,
		}, nil

	case "compress", "resize_crop", "strip_exif", "remove_bg", "edit":
		files := resolveInputFiles(params.Inputs)
		if len(files) == 0 {
			return pluginapi.RunResult{JobID: params.JobID}, imgproc.ErrEmptyInput
		}
		logger.Info("batch action started", "component", "runner", "action", params.Action, "files", len(files))
		var items []imgproc.ImageItem
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return pluginapi.RunResult{JobID: params.JobID}, err
			}
			item, err := imgproc.ProbeFile(f)
			if err != nil {
				logger.Error("batch probe failed", "component", "runner", "action", params.Action, "file", filepath.Base(f), "error", pluginapi.RedactString(err.Error()))
				return pluginapi.RunResult{JobID: params.JobID}, err
			}
			items = append(items, item)
		}
		outDir := firstInput(params.Inputs, "output_dir")
		if outDir == "" {
			outDir = strings.TrimSpace(params.Settings["output_dir"])
		}
		outDir = imgproc.ExpandHomePath(outDir)
		if outDir == "" {
			outDir = filepath.Join(filepath.Dir(files[0]), "mtools-image-out")
		}
		targetFmt, err := imgproc.ParseImageFormat(firstInput(params.Inputs, "format"))
		if err != nil {
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		if targetFmt == "" || params.Action == "strip_exif" {
			targetFmt = imgproc.FormatOriginal
		}
		quality := min(max(intInput(params.Inputs, "quality", intSetting(params.Settings, "default_quality", 82)), 1), 100)
		maxKB := min(max(intInput(params.Inputs, "max_size_kb", 0), 0), 1024*1024)
		rw := max(intInput(params.Inputs, "width", 0), 0)
		rh := max(intInput(params.Inputs, "height", 0), 0)
		resizeMode := parseResizeMode(firstInput(params.Inputs, "resize_mode"))
		var pct float64
		if resizeMode == imgproc.ResizePercent {
			pct = float64(intInput(params.Inputs, "percent", 50))
			if pct <= 0 {
				pct = 50
			}
			rw = 0
			rh = 0
		}

		autoOrient := boolInput(params.Inputs, params.Settings, "auto_orient", true)
		preserveICC := boolInput(params.Inputs, params.Settings, "preserve_icc", true)
		overwrite := boolInput(params.Inputs, params.Settings, "overwrite", false) && params.Action == "strip_exif"
		stripMeta := params.Action == "strip_exif" || boolInput(params.Inputs, params.Settings, "strip_exif", false)

		bgMode := parseBGRemoveMode(firstInput(params.Inputs, "bg_mode"))
		tolerance := min(max(intInput(params.Inputs, "tolerance", 24), 1), 100)

		spec := imgproc.BatchSpec{
			Mode:           params.Action,
			Items:          items,
			TargetFormat:   targetFmt,
			Quality:        quality,
			TargetMaxBytes: int64(maxKB) * 1024,
			AutoDownscale:  maxKB > 0,
			Resize: imgproc.ResizeSpec{
				Mode:       resizeMode,
				Width:      rw,
				Height:     rh,
				Percent:    pct,
				KeepAspect: true,
			},
			BGRemove: imgproc.BGRemoveSpec{
				Mode:           bgMode,
				Tolerance:      tolerance,
				Feather:        2,
				KeyR:           255,
				KeyG:           255,
				KeyB:           255,
				BgFill:         "transparent",
				ModelPath:      strings.TrimSpace(params.Settings["ai_model_path"]),
				RuntimePath:    strings.TrimSpace(params.Settings["onnx_runtime_path"]),
				DataDir:        dataDir,
				SharedToolsDir: params.SharedToolsDir(),
			},
			EditAI: imgproc.InpaintAISpec{
				ModelPath:      strings.TrimSpace(params.Settings["inpaint_model_path"]),
				RuntimePath:    strings.TrimSpace(params.Settings["onnx_runtime_path"]),
				DataDir:        dataDir,
				SharedToolsDir: params.SharedToolsDir(),
			},
			StripMetadata: stripMeta,
			LosslessStrip: params.Action == "strip_exif",
			PreserveICC:   preserveICC,
			AutoOrient:    autoOrient,
			Overwrite:     overwrite,
			OutDir:        outDir,
			Suffix:        "_out",
		}
		j := imgproc.ImageJob{Spec: spec}
		res, err := j.Run(ctx, func(p job.Progress) {
			_ = emit(pluginapi.Progress{
				JobID:   params.JobID,
				Done:    p.Done,
				Total:   p.Total,
				Unit:    p.Unit,
				Message: p.Message,
			})
		})
		if err != nil {
			logger.Error("batch action failed", "component", "runner", "action", params.Action, "error", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		if len(res.Outputs) > 0 {
			if hist := imgproc.NewHistoryStore(dataDir); hist != nil {
				entryID := strings.TrimSpace(params.JobID)
				if entryID == "" {
					entryID = fmt.Sprintf("img-rpc-%d", time.Now().UnixNano())
				}
				outFile := res.Outputs[0]
				histOutDir := outDir
				if outFile != "" {
					histOutDir = filepath.Dir(outFile)
				}
				title := filepath.Base(outFile)
				if title == "" || title == "." {
					title = params.Action
				}
				if hErr := hist.Add(imgproc.HistoryItem{
					ID:          entryID,
					Operation:   params.Action,
					Title:       title,
					Summary:     pluginapi.RedactString(res.Summary),
					OutputFile:  outFile,
					OutputDir:   histOutDir,
					Outputs:     append([]string(nil), res.Outputs...),
					FileCount:   len(res.Outputs),
					Status:      "done",
					CompletedAt: time.Now().UTC(),
				}); hErr != nil {
					logger.Warn("failed to record rpc history", "component", "runner", "err", pluginapi.RedactString(hErr.Error()))
				}
			}
		}
		logger.Info("batch action completed", "component", "runner", "action", params.Action, "outputs", len(res.Outputs))
		return pluginapi.RunResult{
			JobID:   params.JobID,
			Outputs: res.Outputs,
			Summary: res.Summary,
		}, nil

	default:
		logger.Warn("unknown action requested", "component", "runner", "action", params.Action)
		return pluginapi.RunResult{JobID: params.JobID}, imgproc.ErrUnknownAction
	}
}

func firstInput(inputs map[string][]string, key string) string {
	if vals := inputs[key]; len(vals) > 0 {
		return strings.TrimSpace(vals[0])
	}
	return ""
}

func intInput(inputs map[string][]string, key string, fallback int) int {
	if s := firstInput(inputs, key); s != "" {
		if v, err := strconv.Atoi(s); err == nil {
			return v
		}
	}
	return fallback
}

func intSetting(settings map[string]string, key string, fallback int) int {
	if s := strings.TrimSpace(settings[key]); s != "" {
		if v, err := strconv.Atoi(s); err == nil {
			return v
		}
	}
	return fallback
}

func boolInput(inputs map[string][]string, settings map[string]string, key string, fallback bool) bool {
	if s := strings.ToLower(firstInput(inputs, key)); s != "" {
		return s == "true" || s == "1"
	}
	if s := strings.ToLower(strings.TrimSpace(settings[key])); s != "" {
		return s == "true" || s == "1"
	}
	return fallback
}

func parseResizeMode(s string) imgproc.ResizeMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "fit":
		return imgproc.ResizeFit
	case "exact":
		return imgproc.ResizeExact
	case "percent":
		return imgproc.ResizePercent
	default:
		return imgproc.ResizeNone
	}
}

func parseBGRemoveMode(s string) imgproc.BGRemoveMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case string(imgproc.BGRemovePaperLuminance):
		return imgproc.BGRemovePaperLuminance
	case string(imgproc.BGRemoveColorKey):
		return imgproc.BGRemoveColorKey
	case string(imgproc.BGRemoveAISubject):
		return imgproc.BGRemoveAISubject
	default:
		return imgproc.BGRemoveCornerFlood
	}
}

func runMain() int {
	// Detach os.Stdout for JSON-RPC stdio so third-party/WASI libraries cannot corrupt framing.
	rpcOut := os.Stdout
	os.Stdout = os.Stderr

	dataDir := os.Getenv("MTOOLS_PLUGIN_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(os.TempDir(), "mtools-plugin-image")
	}
	live, err := imgui.NewLiveUI(dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mtools-plugin-image: init failed: %v\n", err)
		return 1
	}
	defer func() { _ = live.Close(context.Background()) }()

	identity := pluginapi.InitializeResult{
		Protocol: pluginapi.Protocol,
		PluginID: "com.mtools.image",
		Version:  pluginVersion,
	}
	server := &imageServer{dataDir: dataDir}
	if err := pluginapi.ServeLive(context.Background(), os.Stdin, rpcOut, identity, server, live); err != nil {
		fmt.Fprintf(os.Stderr, "mtools-plugin-image: serve failed: %v\n", err)
		return 1
	}
	return 0
}

// pluginVersion is the plugin version matching manifest.json; release builds
// may inject it via -ldflags "-X main.pluginVersion=<X.Y.Z>".
var pluginVersion = "0.0.1"

func main() {
	os.Exit(runMain())
}
