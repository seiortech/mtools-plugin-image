package imgproc

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
)

// ProcessBatch executes a batch image operation with bounded concurrency and
// atomic file writes.
func ProcessBatch(ctx context.Context, spec BatchSpec, progress func(done, total int, msg string)) (BatchSummary, error) {
	if len(spec.Items) == 0 {
		return BatchSummary{}, ErrEmptyInput
	}
	if !spec.Overwrite && strings.TrimSpace(spec.OutDir) == "" {
		return BatchSummary{}, ErrInvalidOutputDir
	}
	if spec.OutDir != "" {
		if err := os.MkdirAll(spec.OutDir, 0o755); err != nil {
			return BatchSummary{}, fmt.Errorf("%w: %v", ErrInvalidOutputDir, err)
		}
	}

	total := len(spec.Items)
	results := make([]BatchItemResult, total)
	workers := runtime.GOMAXPROCS(0)
	if workers > 4 {
		workers = 4
	}
	if workers > total {
		workers = total
	}
	if workers < 1 {
		workers = 1
	}

	var nextIdx atomic.Int64
	var doneCount atomic.Int64
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}
				idx := int(nextIdx.Add(1) - 1)
				if idx >= total {
					return
				}
				item := spec.Items[idx]
				res := processSingleItem(ctx, item, spec)
				results[idx] = res
				done := int(doneCount.Add(1))
				if progress != nil {
					progress(done, total, item.Name)
				}
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return BatchSummary{}, err
	}

	var summary BatchSummary
	summary.Results = results
	for _, r := range results {
		summary.TotalInputBytes += r.InputBytes
		if r.Err != nil {
			summary.Failed++
			continue
		}
		if r.Skipped {
			summary.Skipped++
			summary.TotalOutputBytes += r.InputBytes
			continue
		}
		summary.Succeeded++
		summary.TotalOutputBytes += r.OutputBytes
	}
	return summary, nil
}

func processSingleItem(ctx context.Context, item ImageItem, spec BatchSpec) BatchItemResult {
	res := BatchItemResult{
		InputPath:  item.Path,
		InputBytes: item.SizeBytes,
	}
	if err := ctx.Err(); err != nil {
		res.Err = err
		return res
	}

	inFmt := item.Format
	if inFmt == "" {
		inFmt = DetectFormatFromExt(item.Path)
	}
	if inFmt == "" {
		res.Err = fmt.Errorf("%w: %s", ErrUnsupportedFormat, item.Name)
		return res
	}

	targetFmt := spec.TargetFormat
	if targetFmt == "" || targetFmt == FormatOriginal {
		targetFmt = inFmt
	}
	if targetFmt == FormatSVG && inFmt != FormatSVG {
		res.Err = fmt.Errorf("%w: cannot convert raster %s to SVG", ErrUnsupportedFormat, inFmt)
		return res
	}

	outPath := resolveOutputPath(item.Path, targetFmt, spec)
	res.OutputPath = outPath

	var outBytes []byte
	var err error

	switch {
	case spec.Mode == "strip_exif" && spec.LosslessStrip && targetFmt == inFmt && (!spec.AutoOrient || item.Meta.Orientation <= 1):
		raw, rerr := os.ReadFile(item.Path)
		if rerr != nil {
			res.Err = rerr
			return res
		}
		outBytes, err = StripMetadataLossless(raw, inFmt, spec.PreserveICC)
	case inFmt == FormatSVG && targetFmt == FormatSVG:
		raw, rerr := os.ReadFile(item.Path)
		if rerr != nil {
			res.Err = rerr
			return res
		}
		outBytes, err = MinifySVG(raw)
	default:
		outBytes, err = processRasterPipeline(ctx, item, inFmt, targetFmt, spec)
	}

	if err != nil {
		res.Err = err
		return res
	}

	if spec.SkipIfLarger && targetFmt == inFmt && item.SizeBytes > 0 && int64(len(outBytes)) >= item.SizeBytes {
		res.Skipped = true
		res.OutputBytes = item.SizeBytes
		return res
	}

	if err := writeFileAtomic(outPath, outBytes); err != nil {
		res.Err = err
		return res
	}
	res.OutputBytes = int64(len(outBytes))
	return res
}

func processRasterPipeline(ctx context.Context, item ImageItem, inFmt, targetFmt ImageFormat, spec BatchSpec) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img, _, err := DecodeImage(item.Path, spec.Resize.Width, spec.Resize.Height)
	if err != nil {
		return nil, err
	}

	if spec.AutoOrient && item.Meta.Orientation > 1 {
		img = ApplyOrientation(img, item.Meta.Orientation)
	}

	if spec.Mode == "remove_bg" {
		var fg *image.NRGBA
		switch spec.BGRemove.Mode {
		case BGRemoveAISubject:
			fg, err = RemoveBackgroundAI(ctx, img, spec.BGRemove, "")
		default:
			fg, err = RemoveBackgroundPureGo(ctx, img, spec.BGRemove)
		}
		if err != nil {
			return nil, err
		}
		img = CompositeBackground(fg, spec.BGRemove.BgFill)
		if targetFmt == FormatJPG && (spec.BGRemove.BgFill == "" || spec.BGRemove.BgFill == "transparent") {
			img = FlattenOpaque(img, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}

	img = ApplyRotateCropResize(img, item.Crop, item.RotateDeg, item.FlipH, spec.Resize)
	if targetFmt == FormatJPG {
		img = FlattenOpaque(img, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	}

	if spec.TargetMaxBytes > 0 {
		return EncodeWithinTargetBytes(ctx, img, targetFmt, spec.Quality, spec.TargetMaxBytes, spec.AutoDownscale)
	}
	var buf bytes.Buffer
	if err := EncodeImage(&buf, img, targetFmt, spec.Quality); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func resolveOutputPath(inputPath string, targetFmt ImageFormat, spec BatchSpec) string {
	ext := FormatExt(targetFmt)
	if ext == "" {
		ext = filepath.Ext(inputPath)
	}
	if spec.Overwrite && strings.EqualFold(filepath.Ext(inputPath), ext) {
		return inputPath
	}

	dir := spec.OutDir
	if dir == "" {
		dir = filepath.Dir(inputPath)
	}
	base := filepath.Base(inputPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	suffix := spec.Suffix
	candidate := filepath.Join(dir, stem+suffix+ext)
	if !spec.Overwrite && filepath.Clean(candidate) == filepath.Clean(inputPath) {
		if suffix == "" {
			suffix = "_out"
		} else {
			suffix += "_out"
		}
		candidate = filepath.Join(dir, stem+suffix+ext)
	}
	return candidate
}

func writeFileAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mtools-img-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, targetPath)
}
