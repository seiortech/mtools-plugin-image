package imgproc

import (
	"context"
	"errors"
	"image"
	"image/color"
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
