package imgproc

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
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
	outPaths := preResolveOutputPaths(spec)
	results := make([]BatchItemResult, total)

	workers := runtime.GOMAXPROCS(0)
	if workers > 4 {
		workers = 4
	}
	if spec.TargetFormat == FormatAVIF || hasLargeBatchItem(spec.Items) {
		if workers > 2 {
			workers = 2
		}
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
				res := processSingleItem(ctx, item, spec, outPaths[idx])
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

func hasLargeBatchItem(items []ImageItem) bool {
	for _, it := range items {
		if int64(it.Width)*int64(it.Height) > 16_000_000 {
			return true
		}
	}
	return false
}

func supportsLosslessStrip(f ImageFormat) bool {
	switch f {
	case FormatJPG, FormatPNG, FormatWebP, FormatSVG:
		return true
	default:
		return false
	}
}

func effectiveItemFormat(item ImageItem, spec BatchSpec) (ImageFormat, ImageFormat) {
	inFmt := item.Format
	if inFmt == "" {
		inFmt = DetectFormatFromExt(item.Path)
	}
	targetFmt := spec.TargetFormat
	if targetFmt == "" || targetFmt == FormatOriginal {
		targetFmt = inFmt
	}
	if spec.Mode == "remove_bg" && (spec.BGRemove.BgFill == "" || spec.BGRemove.BgFill == "transparent") {
		if targetFmt == FormatJPG || targetFmt == FormatSVG {
			targetFmt = FormatPNG
		}
	}
	if spec.Mode == "edit" && item.Edits.HasTransparencyOps() {
		if targetFmt == FormatJPG || targetFmt == FormatSVG {
			targetFmt = FormatPNG
		}
	}
	return inFmt, targetFmt
}

func preResolveOutputPaths(spec BatchSpec) []string {
	outPaths := make([]string, len(spec.Items))
	used := make(map[string]int, len(spec.Items))
	for i, item := range spec.Items {
		_, targetFmt := effectiveItemFormat(item, spec)
		cand := resolveOutputPath(item.Path, targetFmt, spec)
		clean := filepath.Clean(cand)
		if spec.Overwrite && clean == filepath.Clean(item.Path) {
			outPaths[i] = cand
			continue
		}
		if count, exists := used[clean]; exists {
			ext := filepath.Ext(cand)
			stem := strings.TrimSuffix(cand, ext)
			for {
				count++
				alt := fmt.Sprintf("%s_%d%s", stem, count, ext)
				altClean := filepath.Clean(alt)
				if _, taken := used[altClean]; !taken {
					used[clean] = count
					used[altClean] = 1
					cand = alt
					break
				}
			}
		} else {
			used[clean] = 1
		}
		outPaths[i] = cand
	}
	return outPaths
}

func processSingleItem(ctx context.Context, item ImageItem, spec BatchSpec, outPath string) BatchItemResult {
	res := BatchItemResult{
		InputPath:  item.Path,
		InputBytes: item.SizeBytes,
	}
	if err := ctx.Err(); err != nil {
		res.Err = err
		return res
	}

	inFmt, targetFmt := effectiveItemFormat(item, spec)
	if inFmt == "" {
		res.Err = fmt.Errorf("%w: %s", ErrUnsupportedFormat, item.Name)
		return res
	}

	if targetFmt == FormatSVG && inFmt != FormatSVG {
		res.Err = fmt.Errorf("%w: cannot convert raster %s to SVG", ErrUnsupportedFormat, inFmt)
		return res
	}

	if outPath == "" {
		outPath = resolveOutputPath(item.Path, targetFmt, spec)
	}
	res.OutputPath = outPath

	var outBytes []byte
	var err error

	switch {
	case spec.Mode == "strip_exif" && spec.LosslessStrip && supportsLosslessStrip(inFmt) && targetFmt == inFmt && (!spec.AutoOrient || item.Meta.Orientation <= 1):
		info, serr := os.Stat(item.Path)
		if serr != nil {
			res.Err = serr
			return res
		}
		limit := int64(MaxRawFileBytes)
		if inFmt == FormatSVG {
			limit = MaxSVGFileBytes
		}
		if info.Size() > limit {
			res.Err = ErrImageTooLarge
			return res
		}
		raw, rerr := os.ReadFile(item.Path)
		if rerr != nil {
			res.Err = rerr
			return res
		}
		outBytes, err = StripMetadataLossless(raw, inFmt, spec.PreserveICC)
	case inFmt == FormatSVG && targetFmt == FormatSVG:
		info, serr := os.Stat(item.Path)
		if serr != nil {
			res.Err = serr
			return res
		}
		if info.Size() > MaxSVGFileBytes {
			res.Err = ErrImageTooLarge
			return res
		}
		raw, rerr := os.ReadFile(item.Path)
		if rerr != nil {
			res.Err = rerr
			return res
		}
		outBytes, err = MinifySVG(raw)
	default:
		if !spec.SkipIfLarger && spec.TargetMaxBytes == 0 {
			written, serr := streamRasterPipeline(ctx, item, targetFmt, spec, outPath)
			if serr != nil {
				res.Err = serr
				return res
			}
			res.OutputBytes = written
			return res
		}
		outBytes, err = processRasterPipeline(ctx, item, targetFmt, spec)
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

func prepareRasterImage(ctx context.Context, item ImageItem, spec BatchSpec) (image.Image, error) {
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
			fg, err = RemoveBackgroundAI(ctx, img, spec.BGRemove, spec.BGRemove.DataDir)
		default:
			fg, err = RemoveBackgroundPureGo(ctx, img, spec.BGRemove)
		}
		if err != nil {
			return nil, err
		}
		img, err = CompositeBackgroundWithSpec(ctx, fg, spec.BGRemove)
		if err != nil {
			return nil, err
		}
	}

	if spec.Mode == "edit" {
		img, err = ApplyEditStack(ctx, img, item.Edits, spec.EditAI)
		if err != nil {
			return nil, err
		}
	}

	return ApplyRotateCropResize(img, item.Crop, item.RotateDeg, item.FlipH, spec.Resize), nil
}

func streamRasterPipeline(ctx context.Context, item ImageItem, targetFmt ImageFormat, spec BatchSpec, outPath string) (int64, error) {
	img, err := prepareRasterImage(ctx, item, spec)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return streamWriteFileAtomic(outPath, func(w io.Writer) error {
		return EncodeImageWithOptions(w, img, targetFmt, EncodeOptions{Quality: spec.Quality})
	})
}

func processRasterPipeline(ctx context.Context, item ImageItem, targetFmt ImageFormat, spec BatchSpec) ([]byte, error) {
	img, err := prepareRasterImage(ctx, item, spec)
	if err != nil {
		return nil, err
	}
	if spec.TargetMaxBytes > 0 {
		return EncodeWithinTargetBytesWithOptions(ctx, img, targetFmt, EncodeOptions{Quality: spec.Quality}, spec.TargetMaxBytes, spec.AutoDownscale)
	}
	var buf bytes.Buffer
	if err := EncodeImageWithOptions(&buf, img, targetFmt, EncodeOptions{Quality: spec.Quality}); err != nil {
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

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func streamWriteFileAtomic(targetPath string, writeFn func(io.Writer) error) (int64, error) {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, ".mtools-img-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	cw := &countingWriter{w: tmp}
	if err := writeFn(cw); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := replaceFileAtomic(tmpName, targetPath); err != nil {
		return 0, err
	}
	cleanup = false
	return cw.n, nil
}

func writeFileAtomic(targetPath string, data []byte) error {
	_, err := streamWriteFileAtomic(targetPath, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
	return err
}

func replaceFileAtomic(tmpPath, targetPath string) error {
	if err := os.Rename(tmpPath, targetPath); err == nil {
		return nil
	} else if runtime.GOOS != "windows" {
		return err
	}
	// Windows fallback when targetPath already exists.
	backup := targetPath + ".bak.tmp"
	_ = os.Remove(backup)
	hasOrig := false
	if _, statErr := os.Stat(targetPath); statErr == nil {
		if err := os.Rename(targetPath, backup); err == nil {
			hasOrig = true
		}
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		if hasOrig {
			_ = os.Rename(backup, targetPath)
		}
		return err
	}
	if hasOrig {
		_ = os.Remove(backup)
	}
	return nil
}
