package imgproc

import (
	"bufio"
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

	"github.com/seiortech/mtools-sdk/pluginapi"
)

// CaseFoldPath normalizes a file path to an absolute, case-folded key on
// case-insensitive filesystems (Windows, macOS).
func CaseFoldPath(p string) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(clean)
	}
	return clean
}

// ProcessBatch executes a batch image operation with bounded concurrency and
// atomic file writes.
func ProcessBatch(ctx context.Context, spec BatchSpec, progress func(done, total int, msg string)) (BatchSummary, error) {
	if len(spec.Items) == 0 {
		return BatchSummary{}, ErrEmptyInput
	}
	spec.OutDir = ExpandHomePath(spec.OutDir)
	if !spec.Overwrite && strings.TrimSpace(spec.OutDir) == "" {
		return BatchSummary{}, ErrInvalidOutputDir
	}

	total := len(spec.Items)
	outPaths := preResolveOutputPaths(spec)
	if spec.OutDir != "" {
		needsOutDir := false
		for i, it := range spec.Items {
			if !spec.Overwrite || CaseFoldPath(outPaths[i]) != CaseFoldPath(it.Path) {
				needsOutDir = true
				break
			}
		}
		if needsOutDir {
			if err := os.MkdirAll(spec.OutDir, 0o755); err != nil {
				return BatchSummary{}, fmt.Errorf("%w: %w", ErrInvalidOutputDir, err)
			}
		}
	}
	results := make([]BatchItemResult, total)

	workers := runtime.GOMAXPROCS(0)
	if workers > 4 {
		workers = 4
	}
	if spec.TargetFormat == FormatAVIF || hasAVIFBatchItem(spec.Items) || hasLargeBatchItem(spec.Items) {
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

	logger := pluginapi.LoggerFromContext(ctx)
	logger.Info("batch started", "component", "pipeline", "mode", spec.Mode, "files", total, "workers", workers, "target_format", string(spec.TargetFormat))

	var nextIdx atomic.Int64
	var doneCount atomic.Int64
	var progressMu sync.Mutex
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
				if res.Err != nil {
					logger.Warn("batch item failed", "component", "pipeline", "file", filepath.Base(item.Path), "error", pluginapi.RedactString(res.Err.Error()))
				}
				if progress != nil {
					progressMu.Lock()
					done := int(doneCount.Add(1))
					progress(done, total, item.Name)
					progressMu.Unlock()
				} else {
					doneCount.Add(1)
				}
			}
		}()
	}
	wg.Wait()

	var summary BatchSummary
	summary.Results = results
	for _, r := range results {
		if r.Err != nil {
			summary.Failed++
			continue
		}
		summary.TotalInputBytes += r.InputBytes
		if r.Skipped {
			summary.Skipped++
			summary.TotalOutputBytes += r.InputBytes
			continue
		}
		summary.Succeeded++
		summary.TotalOutputBytes += r.OutputBytes
	}

	if err := ctx.Err(); err != nil {
		logger.Info("batch canceled", "component", "pipeline", "mode", spec.Mode, "succeeded", summary.Succeeded)
		return summary, err
	}
	logger.Info("batch completed", "component", "pipeline", "mode", spec.Mode, "succeeded", summary.Succeeded, "skipped", summary.Skipped, "failed", summary.Failed)
	return summary, nil
}

func hasAVIFBatchItem(items []ImageItem) bool {
	for _, it := range items {
		if it.Format == FormatAVIF || DetectFormatFromExt(it.Path) == FormatAVIF {
			return true
		}
	}
	return false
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
		if targetFmt == FormatJPG || targetFmt == FormatSVG || targetFmt == FormatBMP {
			targetFmt = FormatPNG
		}
	}
	if (spec.Mode == "edit" || (spec.ApplyEdits && item.Edits.HasTransparencyOps())) && item.Edits.HasTransparencyOps() {
		if targetFmt == FormatJPG || targetFmt == FormatSVG || targetFmt == FormatBMP {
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
		key := CaseFoldPath(cand)
		if spec.Overwrite && key == CaseFoldPath(item.Path) {
			if _, exists := used[key]; !exists {
				used[key] = 1
				outPaths[i] = cand
				continue
			}
		}
		if count, exists := used[key]; exists {
			ext := filepath.Ext(cand)
			stem := strings.TrimSuffix(cand, ext)
			for {
				count++
				alt := fmt.Sprintf("%s_%d%s", stem, count, ext)
				altKey := CaseFoldPath(alt)
				if _, taken := used[altKey]; !taken {
					used[key] = count
					used[altKey] = 1
					cand = alt
					break
				}
			}
		} else {
			used[key] = 1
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
		limit := int64(MaxRawFileBytes)
		if inFmt == FormatSVG {
			limit = MaxSVGFileBytes
		}
		raw, rerr := readRegularFileBounded(item.Path, limit)
		if rerr != nil {
			res.Err = rerr
			return res
		}
		outBytes, err = StripMetadataLossless(raw, inFmt, spec.PreserveICC)
	case inFmt == FormatSVG && targetFmt == FormatSVG:
		raw, rerr := readRegularFileBounded(item.Path, MaxSVGFileBytes)
		if rerr != nil {
			res.Err = rerr
			return res
		}
		outBytes, err = MinifySVG(raw)
	default:
		if spec.Mode == "strip_exif" && spec.LosslessStrip && targetFmt == inFmt {
			pluginapi.LoggerFromContext(ctx).Debug("strip_exif falling back to raster re-encode", "component", "pipeline", "format", string(inFmt), "orientation", item.Meta.Orientation)
		}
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
		res.OutputPath = ""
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

func readRegularFileBounded(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: not a regular file", ErrUnsupportedFormat)
	}
	if info.Size() > maxBytes {
		return nil, ErrImageTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrImageTooLarge
	}
	return data, nil
}

func prepareRasterImage(ctx context.Context, item ImageItem, spec BatchSpec) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	decW, decH := 0, 0
	if spec.Resize.Mode == ResizeFit || spec.Resize.Mode == ResizeExact {
		decW, decH = spec.Resize.Width, spec.Resize.Height
	}
	img, _, err := DecodeImage(item.Path, decW, decH)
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

	if spec.Mode == "edit" || (spec.ApplyEdits && len(item.Edits.Ops) > 0) {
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
	inExt := filepath.Ext(inputPath)
	sameExt := strings.EqualFold(inExt, ext) ||
		(targetFmt == FormatJPG && strings.EqualFold(inExt, ".jpeg")) ||
		(targetFmt == FormatTIFF && strings.EqualFold(inExt, ".tif"))
	if spec.Overwrite && sameExt {
		return inputPath
	}

	dir := ExpandHomePath(spec.OutDir)
	if dir == "" {
		dir = filepath.Dir(inputPath)
	}
	base := filepath.Base(inputPath)
	stem := strings.TrimSuffix(base, inExt)
	suffix := spec.Suffix
	candidate := filepath.Join(dir, stem+suffix+ext)
	if !spec.Overwrite && CaseFoldPath(candidate) == CaseFoldPath(inputPath) {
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

	mode := os.FileMode(0o644)
	if info, serr := os.Stat(targetPath); serr == nil {
		mode = info.Mode().Perm()
	}

	bw := bufio.NewWriterSize(tmp, 64*1024)
	cw := &countingWriter{w: bw}
	if err := writeFn(cw); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := bw.Flush(); err != nil {
		_ = tmp.Close()
		return 0, err
	}
	if err := tmp.Chmod(mode); err != nil {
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
	// Windows fallback when targetPath already exists: use unique temp backup name.
	var backup string
	hasOrig := false
	if _, statErr := os.Stat(targetPath); statErr == nil {
		bakFile, berr := os.CreateTemp(filepath.Dir(targetPath), ".mtools-bak-*")
		if berr == nil {
			backup = bakFile.Name()
			_ = bakFile.Close()
			_ = os.Remove(backup)
			if err := os.Rename(targetPath, backup); err == nil {
				hasOrig = true
			}
		}
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		if hasOrig {
			if rerr := os.Rename(backup, targetPath); rerr != nil {
				return fmt.Errorf("%w (backup restore failed: %v)", err, rerr)
			}
		}
		return err
	}
	if hasOrig {
		_ = os.Remove(backup)
	}
	return nil
}
