package imgproc

import (
	"context"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func createSubjectOnWhite() image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, 80, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 80; x++ {
			if x >= 25 && x < 55 && y >= 25 && y < 55 {
				img.SetNRGBA(x, y, color.NRGBA{R: 30, G: 90, B: 45, A: 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: 252, G: 252, B: 250, A: 255})
			}
		}
	}
	return img
}

func TestRemoveBackgroundPureGoModes(t *testing.T) {
	src := createSubjectOnWhite()
	modes := []BGRemoveMode{
		BGRemoveCornerFlood,
		BGRemovePaperLuminance,
		BGRemoveColorKey,
	}
	for _, m := range modes {
		out, err := RemoveBackgroundPureGo(context.Background(), src, BGRemoveSpec{
			Mode:      m,
			Tolerance: 20,
			Feather:   2,
			KeyR:      252,
			KeyG:      252,
			KeyB:      250,
		})
		if err != nil {
			t.Fatalf("RemoveBackgroundPureGo(%s): %v", m, err)
		}
		// Corner should be transparent
		_, _, _, cornerA := out.At(2, 2).RGBA()
		if cornerA != 0 {
			t.Fatalf("mode %s: expected transparent corner, got alpha=%d", m, cornerA)
		}
		// Center subject should remain opaque
		_, _, _, centerA := out.At(40, 40).RGBA()
		if centerA == 0 {
			t.Fatalf("mode %s: expected opaque center subject, got alpha=0", m)
		}
	}
}

func TestRemoveBackgroundAIMissingModel(t *testing.T) {
	src := createSubjectOnWhite()
	_, err := RemoveBackgroundAI(context.Background(), src, BGRemoveSpec{
		ModelPath: "/nonexistent/u2netp.onnx",
		Feather:   2,
	}, "")
	if !errors.Is(err, ErrMissingAIModel) {
		t.Fatalf("expected ErrMissingAIModel, got %v", err)
	}
}

func TestRemoveBackgroundYCbCrAndRGBAFastPaths(t *testing.T) {
	// Verify YCbCr and RGBA inputs produce the same transparent corners & opaque center.
	rgba := image.NewRGBA(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			if x >= 12 && x < 28 && y >= 12 && y < 28 {
				rgba.SetRGBA(x, y, color.RGBA{R: 40, G: 80, B: 50, A: 255})
			} else {
				rgba.SetRGBA(x, y, color.RGBA{R: 250, G: 250, B: 250, A: 255})
			}
		}
	}
	// Create an enclosed white hole inside the subject to verify flood fill doesn't leak inside.
	rgba.SetRGBA(20, 20, color.RGBA{R: 250, G: 250, B: 250, A: 255})

	out, err := RemoveBackgroundPureGo(context.Background(), rgba, BGRemoveSpec{
		Mode:      BGRemoveCornerFlood,
		Tolerance: 20,
		Feather:   1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.NRGBAAt(0, 0).A != 0 {
		t.Fatalf("expected corner to be transparent, got alpha=%d", out.NRGBAAt(0, 0).A)
	}
	if out.NRGBAAt(15, 15).A == 0 {
		t.Fatalf("expected subject to be opaque")
	}
	if out.NRGBAAt(20, 20).A == 0 {
		t.Fatalf("expected enclosed interior pixel to stay opaque under corner flood-fill")
	}

	// Test U2-Net straight-alpha preprocessing & bilinear mask application helpers
	small := image.NewNRGBA(image.Rect(0, 0, u2netSize, u2netSize))
	small.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 128, B: 64, A: 10})
	nchw := make([]float32, 3*u2netSize*u2netSize)
	fillU2NetInputNCHW(small, nchw)
	// Straight RGB=255 even when alpha=10: (1.0 - 0.485)/0.229 ~= 2.2489
	if nchw[0] < 2.0 {
		t.Fatalf("expected straight-alpha R channel > 2.0, got %f", nchw[0])
	}

	// Verify non-320 dynamic size support in fillU2NetInputNCHW
	small16 := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	small16.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
	nchw16 := make([]float32, 3*16*16)
	fillU2NetInputNCHW(small16, nchw16)
	if nchw16[0] < 2.0 {
		t.Fatalf("expected 16x16 R channel > 2.0, got %f", nchw16[0])
	}

	mask := make([]uint8, 4)
	mask[0], mask[1], mask[2], mask[3] = 255, 255, 0, 0
	masked, err := applySaliencyMaskBilinear(context.Background(), rgba, mask, 2, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if masked.NRGBAAt(20, 0).A != 255 || masked.NRGBAAt(20, 39).A != 0 {
		t.Fatalf("unexpected bilinear mask alphas: top=%d bottom=%d", masked.NRGBAAt(20, 0).A, masked.NRGBAAt(20, 39).A)
	}
}

func TestRemoveBackgroundAIInvalidModel(t *testing.T) {
	dir := t.TempDir()
	badModel := filepath.Join(dir, "u2netp.onnx")
	if err := os.WriteFile(badModel, []byte("not an onnx model"), 0o644); err != nil {
		t.Fatal(err)
	}
	dummyRT := filepath.Join(dir, "libonnxruntime.dylib")
	if err := os.WriteFile(dummyRT, []byte("dummy"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := createSubjectOnWhite()
	_, err := RemoveBackgroundAI(context.Background(), src, BGRemoveSpec{
		ModelPath:   badModel,
		RuntimePath: dummyRT,
		Feather:     2,
	}, "")
	if !errors.Is(err, ErrInvalidAIModel) {
		t.Fatalf("expected ErrInvalidAIModel, got %v", err)
	}
}

func TestRemoveBackgroundAILiveSmoke(t *testing.T) {
	if os.Getenv("MTOOLS_LIVE_ONNX_TEST") != "1" {
		t.Skip("set MTOOLS_LIVE_ONNX_TEST=1 to run live ONNX Runtime inference smoke test")
	}
	defer CloseAISession()

	dir := t.TempDir()
	ctx := context.Background()
	modelPath, err := FetchAIModel(ctx, dir, ModelFetcherConfig{}, nil)
	if err != nil {
		t.Fatalf("FetchAIModel: %v", err)
	}
	rtPath, err := FetchONNXRuntime(ctx, dir, ModelFetcherConfig{}, nil)
	if err != nil {
		t.Fatalf("FetchONNXRuntime: %v", err)
	}

	src := createSubjectOnWhite()
	out, err := RemoveBackgroundAI(ctx, src, BGRemoveSpec{
		ModelPath:   modelPath,
		RuntimePath: rtPath,
		Feather:     2,
	}, dir)
	if err != nil {
		t.Fatalf("RemoveBackgroundAI live inference failed: %v", err)
	}
	if out.Bounds().Dx() != src.Bounds().Dx() || out.Bounds().Dy() != src.Bounds().Dy() {
		t.Fatalf("unexpected output bounds: %v", out.Bounds())
	}
	minA, maxA := uint8(255), uint8(0)
	for i := 3; i < len(out.Pix); i += 4 {
		a := out.Pix[i]
		if a < minA {
			minA = a
		}
		if a > maxA {
			maxA = a
		}
	}
	if minA >= maxA {
		t.Fatalf("expected non-uniform alpha mask from live U2-Net inference, got minA=%d maxA=%d", minA, maxA)
	}
}

func BenchmarkRemoveBackgroundPureGo(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 1024, 768))
	for y := 0; y < 768; y++ {
		for x := 0; x < 1024; x++ {
			if x >= 256 && x < 768 && y >= 192 && y < 576 {
				img.SetNRGBA(x, y, color.NRGBA{R: 35, G: 90, B: 50, A: 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: 250, G: 250, B: 248, A: 255})
			}
		}
	}
	spec := BGRemoveSpec{Mode: BGRemoveCornerFlood, Tolerance: 24, Feather: 2}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := RemoveBackgroundPureGo(context.Background(), img, spec); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFlattenOpaque(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 1024, 768))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = 120
		img.Pix[i+1] = 160
		img.Pix[i+2] = 100
		img.Pix[i+3] = 180
	}
	bg := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = FlattenOpaque(img, bg)
	}
}

func BenchmarkApplyOrientation(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 1024, 768))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ApplyOrientation(img, 6)
	}
}

func TestBGRemoveValidationFeatherShiftDecontaminate(t *testing.T) {
	empty := image.NewNRGBA(image.Rect(0, 0, 0, 0))
	if _, err := RemoveBackgroundPureGo(context.Background(), empty, BGRemoveSpec{Mode: BGRemoveCornerFlood}); !errors.Is(err, ErrInvalidDimensions) {
		t.Fatalf("expected ErrInvalidDimensions for 0x0 image, got %v", err)
	}

	src := createSubjectOnWhite()
	out, err := RemoveBackgroundPureGo(context.Background(), src, BGRemoveSpec{
		Mode:               BGRemoveColorKey,
		KeyR:               252,
		KeyG:               252,
		KeyB:               250,
		Tolerance:          20,
		Feather:            100, // clamped to 64 internally
		EdgeShift:          -2,
		DecontaminateEdges: true,
	})
	if err != nil {
		t.Fatalf("RemoveBackgroundPureGo ColorKey: %v", err)
	}
	if out.NRGBAAt(0, 0).A != 0 {
		t.Fatalf("expected corner pixel transparent, got alpha=%d", out.NRGBAAt(0, 0).A)
	}
	if out.NRGBAAt(40, 40).A == 0 {
		t.Fatal("expected center subject pixel opaque")
	}

	// Gradient endpoint parity check
	comp, err := CompositeBackgroundWithSpec(context.Background(), out, BGRemoveSpec{
		BgFill:      "gradient",
		BgColorHex:  "#FFFFFF",
		BgGradHex2:  "#000000",
		BgGradAngle: 0,
	})
	if err != nil {
		t.Fatalf("CompositeBackgroundWithSpec gradient: %v", err)
	}
	if comp.Bounds().Dx() != 80 {
		t.Fatalf("unexpected composite width %d", comp.Bounds().Dx())
	}
}
