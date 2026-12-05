package imgproc

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func createTestPNG(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x * 255) / max(w, 1)),
				G: uint8((y * 255) / max(h, 1)),
				B: 140,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := EncodeImage(&buf, img, FormatPNG, 85); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write test png: %v", err)
	}
	return path
}

func TestCompressAndConvertFormats(t *testing.T) {
	dir := t.TempDir()
	inPath := createTestPNG(t, dir, "sample.png", 120, 80)
	item, err := ProbeFile(inPath)
	if err != nil {
		t.Fatalf("ProbeFile: %v", err)
	}
	if item.Width != 120 || item.Height != 80 {
		t.Fatalf("unexpected dimensions %dx%d", item.Width, item.Height)
	}

	formats := []ImageFormat{FormatWebP, FormatAVIF, FormatJPG, FormatPNG}
	for _, fmtTarget := range formats {
		outDir := filepath.Join(dir, string(fmtTarget))
		summary, err := ProcessBatch(context.Background(), BatchSpec{
			Mode:         "compress",
			Items:        []ImageItem{item},
			TargetFormat: fmtTarget,
			Quality:      80,
			OutDir:       outDir,
		}, nil)
		if err != nil {
			t.Fatalf("ProcessBatch(%s): %v", fmtTarget, err)
		}
		if summary.Succeeded != 1 || summary.Failed != 0 {
			t.Fatalf("ProcessBatch(%s) unexpected summary: %+v", fmtTarget, summary)
		}
		outItem, err := ProbeFile(summary.Results[0].OutputPath)
		if err != nil {
			t.Fatalf("ProbeFile(%s output): %v", fmtTarget, err)
		}
		if outItem.Width != 120 || outItem.Height != 80 {
			t.Fatalf("output(%s) dimensions = %dx%d, want 120x80", fmtTarget, outItem.Width, outItem.Height)
		}
	}
}

func TestSVGRasterizeAndMinify(t *testing.T) {
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "icon.svg")
	svgSrc := `<?xml version="1.0" encoding="UTF-8"?>
<!-- comment to strip -->
<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64" viewBox="0 0 64 64">
  <rect x="4" y="4" width="56" height="56" fill="#6B8064"/>
</svg>`
	if err := os.WriteFile(svgPath, []byte(svgSrc), 0o644); err != nil {
		t.Fatalf("write svg: %v", err)
	}
	item, err := ProbeFile(svgPath)
	if err != nil {
		t.Fatalf("ProbeFile(svg): %v", err)
	}

	// Rasterize SVG -> PNG
	outDir := filepath.Join(dir, "out-png")
	summary, err := ProcessBatch(context.Background(), BatchSpec{
		Mode:         "compress",
		Items:        []ImageItem{item},
		TargetFormat: FormatPNG,
		Resize:       ResizeSpec{Mode: ResizeExact, Width: 128, Height: 128},
		OutDir:       outDir,
	}, nil)
	if err != nil {
		t.Fatalf("SVG->PNG: %v", err)
	}
	if summary.Succeeded != 1 {
		t.Fatalf("expected 1 succeeded, got %+v", summary)
	}
	outPNG, err := ProbeFile(summary.Results[0].OutputPath)
	if err != nil {
		t.Fatalf("ProbeFile(out png): %v", err)
	}
	if outPNG.Width != 128 || outPNG.Height != 128 {
		t.Fatalf("SVG->PNG dims = %dx%d, want 128x128", outPNG.Width, outPNG.Height)
	}

	// Minify SVG -> SVG
	minDir := filepath.Join(dir, "out-svg")
	minSum, err := ProcessBatch(context.Background(), BatchSpec{
		Mode:         "compress",
		Items:        []ImageItem{item},
		TargetFormat: FormatSVG,
		OutDir:       minDir,
	}, nil)
	if err != nil {
		t.Fatalf("SVG->SVG: %v", err)
	}
	minBytes, err := os.ReadFile(minSum.Results[0].OutputPath)
	if err != nil {
		t.Fatalf("read minified svg: %v", err)
	}
	if strings.Contains(string(minBytes), "comment to strip") {
		t.Fatalf("expected SVG comment to be stripped, got: %s", string(minBytes))
	}
}

func TestTargetMaxBytesAndCropResize(t *testing.T) {
	dir := t.TempDir()
	inPath := createTestPNG(t, dir, "large.png", 640, 480)
	item, err := ProbeFile(inPath)
	if err != nil {
		t.Fatalf("ProbeFile: %v", err)
	}
	item.Crop = CropRect{X: 0.25, Y: 0.25, W: 0.5, H: 0.5}

	outDir := filepath.Join(dir, "target")
	summary, err := ProcessBatch(context.Background(), BatchSpec{
		Mode:           "resize_crop",
		Items:          []ImageItem{item},
		TargetFormat:   FormatJPG,
		Quality:        90,
		TargetMaxBytes: 10 * 1024, // 10 KB
		AutoDownscale:  true,
		OutDir:         outDir,
	}, nil)
	if err != nil {
		t.Fatalf("ProcessBatch target bytes: %v", err)
	}
	if summary.Succeeded != 1 {
		t.Fatalf("expected 1 succeeded, got %+v", summary)
	}
	if summary.Results[0].OutputBytes > 10*1024 {
		t.Fatalf("output size %d exceeds 10KB target", summary.Results[0].OutputBytes)
	}
}

func TestDecodeGuardsAndDetach(t *testing.T) {
	dir := t.TempDir()

	// 0-byte file rejected by ProbeFile and DecodeImage
	emptyPath := filepath.Join(dir, "empty.png")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ProbeFile(emptyPath); err == nil {
		t.Fatalf("expected error probing 0-byte png")
	}
	if _, _, err := DecodeImage(emptyPath, 0, 0); err == nil {
		t.Fatalf("expected error decoding 0-byte png")
	}

	// Non-SVG file with .svg extension rejected
	badSVG := filepath.Join(dir, "fake.svg")
	if err := os.WriteFile(badSVG, []byte("not an svg document"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ProbeFile(badSVG); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("expected ErrUnsupportedFormat for fake svg, got %v", err)
	}

	// Dimension bomb validation
	if err := validateImageDimensions(20000, 100); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("expected ErrImageTooLarge for 20000px edge, got %v", err)
	}
	if err := validateImageDimensions(9000, 9000); !errors.Is(err, ErrImageTooLarge) {
		t.Fatalf("expected ErrImageTooLarge for 81MP, got %v", err)
	}

	// Extreme resize target is clamped instead of OOMing
	src := image.NewNRGBA(image.Rect(0, 0, 32, 16))
	out := ApplyRotateCropResize(src, DefaultCropRect(), 0, false, ResizeSpec{
		Mode:  ResizeExact,
		Width: 99999,
	})
	if out.Bounds().Dx() > MaxResizeEdge {
		t.Fatalf("expected clamped width <= %d, got %d", MaxResizeEdge, out.Bounds().Dx())
	}

	// WebP native decode & AVIF detach
	inPath := createTestPNG(t, dir, "src.png", 32, 24)
	item, err := ProbeFile(inPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, fmtTarget := range []ImageFormat{FormatWebP, FormatAVIF} {
		outDir := filepath.Join(dir, string(fmtTarget))
		sum, err := ProcessBatch(context.Background(), BatchSpec{
			Mode:         "compress",
			Items:        []ImageItem{item},
			TargetFormat: fmtTarget,
			Quality:      80,
			OutDir:       outDir,
		}, nil)
		if err != nil || sum.Succeeded != 1 {
			t.Fatalf("ProcessBatch(%s) failed: err=%v sum=%+v", fmtTarget, err, sum)
		}
		decoded, gotFmt, err := DecodeImage(sum.Results[0].OutputPath, 0, 0)
		if err != nil || gotFmt != fmtTarget || decoded.Bounds().Dx() != 32 || decoded.Bounds().Dy() != 24 {
			t.Fatalf("DecodeImage(%s) = %v, fmt=%s, err=%v", fmtTarget, decoded, gotFmt, err)
		}
	}
}

func TestProcessBatchDuplicateBasenamesAndAVIFStrip(t *testing.T) {
	dir := t.TempDir()
	dirA := filepath.Join(dir, "a")
	dirB := filepath.Join(dir, "b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	p1 := createTestPNG(t, dirA, "photo.png", 24, 24)
	p2 := createTestPNG(t, dirB, "photo.png", 24, 24)
	it1, err := ProbeFile(p1)
	if err != nil {
		t.Fatal(err)
	}
	it2, err := ProbeFile(p2)
	if err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(dir, "out")
	sum, err := ProcessBatch(context.Background(), BatchSpec{
		Mode:         "compress",
		Items:        []ImageItem{it1, it2},
		TargetFormat: FormatJPG,
		Quality:      85,
		OutDir:       outDir,
	}, nil)
	if err != nil || sum.Succeeded != 2 {
		t.Fatalf("ProcessBatch duplicate basenames: err=%v sum=%+v", err, sum)
	}
	if sum.Results[0].OutputPath == sum.Results[1].OutputPath {
		t.Fatalf("expected distinct output paths for duplicate basenames, got %q", sum.Results[0].OutputPath)
	}

	// AVIF in strip_exif mode falls back to raster re-encode cleanly without ErrUnsupportedFormat
	avifOut := filepath.Join(dir, "avif-src")
	sumA, err := ProcessBatch(context.Background(), BatchSpec{
		Mode:         "compress",
		Items:        []ImageItem{it1},
		TargetFormat: FormatAVIF,
		Quality:      80,
		OutDir:       avifOut,
	}, nil)
	if err != nil || sumA.Succeeded != 1 {
		t.Fatalf("create avif: %v", err)
	}
	avifItem, err := ProbeFile(sumA.Results[0].OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	stripSum, err := ProcessBatch(context.Background(), BatchSpec{
		Mode:          "strip_exif",
		Items:         []ImageItem{avifItem},
		TargetFormat:  FormatOriginal,
		LosslessStrip: true,
		OutDir:        filepath.Join(dir, "avif-stripped"),
	}, nil)
	if err != nil || stripSum.Succeeded != 1 {
		t.Fatalf("strip_exif on AVIF failed: err=%v sum=%+v", err, stripSum)
	}

	// Transparent remove_bg on JPG promotes to PNG
	jpgPath := filepath.Join(dir, "sample.jpg")
	img, _, _ := DecodeImage(p1, 0, 0)
	var jbuf bytes.Buffer
	if err := EncodeImage(&jbuf, img, FormatJPG, 85); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jpgPath, jbuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	jpgItem, err := ProbeFile(jpgPath)
	if err != nil {
		t.Fatal(err)
	}
	bgSum, err := ProcessBatch(context.Background(), BatchSpec{
		Mode:         "remove_bg",
		Items:        []ImageItem{jpgItem},
		TargetFormat: FormatOriginal,
		BGRemove: BGRemoveSpec{
			Mode:   BGRemoveCornerFlood,
			BgFill: "transparent",
		},
		OutDir: filepath.Join(dir, "bg-out"),
	}, nil)
	if err != nil || bgSum.Succeeded != 1 {
		t.Fatalf("remove_bg on JPG: err=%v sum=%+v", err, bgSum)
	}
	if filepath.Ext(bgSum.Results[0].OutputPath) != ".png" {
		t.Fatalf("expected transparent remove_bg on JPG to emit .png, got %s", bgSum.Results[0].OutputPath)
	}
}

func TestComputeOutputDimensionsParity(t *testing.T) {
	w, h := ComputeOutputDimensions(1000, 500, 6, 0, true, DefaultCropRect(), ResizeSpec{
		Mode:  ResizeExact,
		Width: 250,
	})
	if w != 250 || h != 500 {
		t.Fatalf("single-axis oriented ResizeExact = %dx%d, want 250x500", w, h)
	}
	w2, h2 := ComputeOutputDimensions(1000, 500, 1, 0, true, CropRect{X: 0, Y: 0, W: 0.5, H: 0.5}, ResizeSpec{
		Mode:    ResizePercent,
		Percent: 50,
	})
	if w2 != 250 || h2 != 125 {
		t.Fatalf("crop+percent = %dx%d, want 250x125", w2, h2)
	}
}

func TestFormatsSniffingCropNaNAndBatchCompose(t *testing.T) {
	// 1. Format encode/decode + magic-byte sniffing for GIF, BMP, TIFF, ICO
	src := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 50, G: 120, B: 80, A: 255})
		}
	}
	for _, tc := range []struct {
		fmt ImageFormat
		ext string
	}{
		{FormatGIF, ".gif"},
		{FormatBMP, ".bmp"},
		{FormatTIFF, ".tiff"},
		{FormatICO, ".ico"},
	} {
		var buf bytes.Buffer
		if err := EncodeImageWithOptions(&buf, src, tc.fmt, EncodeOptions{Quality: 85}); err != nil {
			t.Fatalf("EncodeImage %s: %v", tc.fmt, err)
		}
		if got := DetectFormatFromBytes(buf.Bytes()); got != tc.fmt {
			t.Fatalf("DetectFormatFromBytes(%s) = %s", tc.fmt, got)
		}
		p := filepath.Join(t.TempDir(), "file.bin")
		if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		dec, dfmt, err := DecodeImage(p, 0, 0)
		if err != nil || dfmt != tc.fmt || dec.Bounds().Dx() != 16 {
			t.Fatalf("DecodeImage %s: fmt=%s err=%v", tc.fmt, dfmt, err)
		}
	}

	// 2. CropRect.Clamp() with negative origin and thin-banner target size
	cr := CropRect{X: -0.2, Y: -0.1, W: 0.5, H: 0.5}.Clamp()
	if cr.X != 0 || cr.Y != 0 {
		t.Fatalf("expected clamped origin (0,0), got %+v", cr)
	}
	banner := image.NewNRGBA(image.Rect(0, 0, 1200, 16))
	if res, err := EncodeWithinTargetBytes(context.Background(), banner, FormatJPG, 85, 2048, true); err != nil || len(res) == 0 {
		t.Fatalf("EncodeWithinTargetBytes thin banner: len=%d err=%v", len(res), err)
	}

	// 3. ProcessBatch ApplyEdits composition + failed item excluded from TotalInputBytes
	dir := t.TempDir()
	p := createTestPNG(t, dir, "editme.png", 32, 32)
	it, err := ProbeFile(p)
	if err != nil {
		t.Fatal(err)
	}
	it.Edits.Adjust.Brightness = 20
	missing := ImageItem{Path: filepath.Join(dir, "missing.png"), SizeBytes: 999999, Format: FormatPNG}
	sum, err := ProcessBatch(context.Background(), BatchSpec{
		Mode:         "compress",
		Items:        []ImageItem{it, missing},
		TargetFormat: FormatPNG,
		Quality:      85,
		ApplyEdits:   true,
		OutDir:       filepath.Join(dir, "out"),
	}, nil)
	if err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}
	if sum.Succeeded != 1 || sum.Failed != 1 {
		t.Fatalf("expected 1 succeeded, 1 failed, got %+v", sum)
	}
	if sum.TotalInputBytes >= 999999 {
		t.Fatalf("expected failed item bytes excluded from TotalInputBytes, got %d", sum.TotalInputBytes)
	}
}
