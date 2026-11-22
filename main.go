package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/seiortech/mtools-plugin-image/imgui"
	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

type imageServer struct {
	dataDir string
}

func (s *imageServer) Inspect(ctx context.Context, params pluginapi.InspectParams) (pluginapi.InspectResult, error) {
	modelPath, rtPath, modelErr := imgproc.ResolveAIModelPaths(
		s.dataDir,
		params.Settings["ai_model_path"],
		params.Settings["onnx_runtime_path"],
	)
	helper := pluginapi.HelperStatus{
		Found:   modelErr == nil,
		Path:    modelPath,
		Message: "Pure-Go background removal ready; AI U2-Net ONNX model not installed.",
	}
	if modelErr == nil {
		helper.Message = fmt.Sprintf("AI Model (%s) + Runtime (%s) ready.", filepath.Base(modelPath), filepath.Base(rtPath))
	}

	if files := params.Inputs["files"]; len(files) > 0 {
		var metaLines []string
		for _, f := range files {
			item, err := imgproc.ProbeFile(f)
			if err != nil {
				metaLines = append(metaLines, fmt.Sprintf("%s: error (%v)", filepath.Base(f), err))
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
			HelperStatus: map[string]pluginapi.HelperStatus{"ai_u2net": helper},
		}, nil
	}

	return pluginapi.InspectResult{
		HelperStatus: map[string]pluginapi.HelperStatus{"ai_u2net": helper},
		Logs:         []string{helper.Message},
	}, nil
}

func (s *imageServer) Run(ctx context.Context, params pluginapi.RunParams, emit func(pluginapi.Progress) error) (pluginapi.RunResult, error) {
	switch params.Action {
	case "fetch_ai_model":
		_ = emit(pluginapi.Progress{
			JobID:   params.JobID,
			Done:    5,
			Total:   100,
			Unit:    "%",
			Message: "Downloading U2-Net ONNX model & runtime...",
		})
		targetRoot := params.SharedToolsDir()
		if targetRoot == "" {
			targetRoot = s.dataDir
		}
		modelPath, err := imgproc.FetchAIModelAndRuntime(ctx, targetRoot, imgproc.ModelFetcherConfig{}, func(done, total float64, stage string) {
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
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		return pluginapi.RunResult{
			JobID:   params.JobID,
			Outputs: []string{modelPath},
			Summary: "AI model installed at " + modelPath,
		}, nil

	case "compress", "resize_crop", "strip_exif", "remove_bg":
		files := params.Inputs["files"]
		if len(files) == 0 {
			return pluginapi.RunResult{JobID: params.JobID}, imgproc.ErrEmptyInput
		}
		var items []imgproc.ImageItem
		for _, f := range files {
			item, err := imgproc.ProbeFile(f)
			if err != nil {
				return pluginapi.RunResult{JobID: params.JobID}, err
			}
			items = append(items, item)
		}
		outDir := firstInput(params.Inputs, "output_dir")
		if outDir == "" {
			outDir = strings.TrimSpace(params.Settings["output_dir"])
		}
		if outDir == "" {
			outDir = filepath.Join(filepath.Dir(files[0]), "mtools-image-out")
		}
		targetFmt, err := imgproc.ParseImageFormat(firstInput(params.Inputs, "format"))
		if err != nil {
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		if targetFmt == "" {
			targetFmt = imgproc.FormatOriginal
		}
		quality := intInput(params.Inputs, "quality", 82)
		spec := imgproc.BatchSpec{
			Mode:          params.Action,
			Items:         items,
			TargetFormat:  targetFmt,
			Quality:       quality,
			LosslessStrip: params.Action == "strip_exif",
			PreserveICC:   true,
			AutoOrient:    true,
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
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		return pluginapi.RunResult{
			JobID:   params.JobID,
			Outputs: res.Outputs,
			Summary: res.Summary,
		}, nil

	default:
		return pluginapi.RunResult{JobID: params.JobID}, errors.New("unknown action")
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

func main() {
	dataDir := os.Getenv("MTOOLS_PLUGIN_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(os.TempDir(), "mtools-plugin-image")
	}
	live, err := imgui.NewLiveUI(dataDir)
	if err != nil {
		os.Exit(1)
	}
	identity := pluginapi.InitializeResult{
		Protocol: pluginapi.Protocol,
		PluginID: "com.mtools.image",
		Version:  "1.0.0",
	}
	server := &imageServer{dataDir: dataDir}
	if err := pluginapi.ServeLive(context.Background(), os.Stdin, os.Stdout, identity, server, live); err != nil {
		os.Exit(1)
	}
}
