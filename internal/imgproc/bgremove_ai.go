package imgproc

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"sync"

	"github.com/amikos-tech/pure-onnx/ort"
	"github.com/disintegration/imaging"
)

var (
	ortInitMu    sync.Mutex
	ortInitReady bool
)

func ensureORT(runtimePath string) error {
	ortInitMu.Lock()
	defer ortInitMu.Unlock()
	if ortInitReady {
		return nil
	}
	if err := ort.SetSharedLibraryPath(runtimePath); err != nil {
		return err
	}
	if err := ort.InitializeEnvironment(); err != nil {
		return err
	}
	ortInitReady = true
	return nil
}

// RemoveBackgroundAI runs U2-Net (320x320) saliency segmentation via pure-onnx
// without CGo and applies the resulting alpha mask to src.
func RemoveBackgroundAI(ctx context.Context, src image.Image, spec BGRemoveSpec, dataDir string) (*image.NRGBA, error) {
	if src == nil {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	modelPath, runtimePath, err := ResolveAIModelPaths(dataDir, spec.ModelPath, spec.RuntimePath)
	if err != nil {
		return nil, err
	}
	if err := ensureORT(runtimePath); err != nil {
		return nil, fmt.Errorf("init ONNX runtime: %w", err)
	}

	const netSize = 320
	resized := imaging.Resize(src, netSize, netSize, imaging.Linear)
	nchw := make([]float32, 1*3*netSize*netSize)
	mean := [3]float32{0.485, 0.456, 0.406}
	std := [3]float32{0.229, 0.224, 0.225}
	plane := netSize * netSize
	rb := resized.Bounds()
	for y := 0; y < netSize; y++ {
		for x := 0; x < netSize; x++ {
			r, g, b, _ := resized.At(rb.Min.X+x, rb.Min.Y+y).RGBA()
			idx := y*netSize + x
			nchw[0*plane+idx] = (float32(r)/65535.0 - mean[0]) / std[0]
			nchw[1*plane+idx] = (float32(g)/65535.0 - mean[1]) / std[1]
			nchw[2*plane+idx] = (float32(b)/65535.0 - mean[2]) / std[2]
		}
	}

	inTensor, err := ort.NewTensor(ort.NewShape(1, 3, netSize, netSize), nchw)
	if err != nil {
		return nil, err
	}
	defer inTensor.Destroy()

	outData := make([]float32, netSize*netSize)
	outTensor, err := ort.NewTensor(ort.NewShape(1, 1, netSize, netSize), outData)
	if err != nil {
		return nil, err
	}
	defer outTensor.Destroy()

	sess, err := openU2NetSession(modelPath, inTensor, outTensor)
	if err != nil {
		return nil, err
	}
	defer sess.Destroy()

	if err := sess.Run(); err != nil {
		return nil, fmt.Errorf("ONNX inference: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Normalize saliency scores to [0..255] grayscale mask.
	minV, maxV := outData[0], outData[0]
	for _, v := range outData {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	span := maxV - minV
	if span < 1e-6 {
		span = 1
	}

	maskSmall := image.NewGray(image.Rect(0, 0, netSize, netSize))
	for y := 0; y < netSize; y++ {
		for x := 0; x < netSize; x++ {
			norm := float64(outData[y*netSize+x]-minV) / float64(span)
			if norm < 0 {
				norm = 0
			} else if norm > 1 {
				norm = 1
			}
			maskSmall.SetGray(x, y, color.Gray{Y: uint8(math.Round(norm * 255))})
		}
	}

	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	maskFull := imaging.Resize(maskSmall, w, h, imaging.Linear)
	mb := maskFull.Bounds()

	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			px := toNRGBA(src.At(b.Min.X+x, b.Min.Y+y))
			mVal := maskFull.NRGBAAt(mb.Min.X+x, mb.Min.Y+y).R
			px.A = uint8(uint16(px.A) * uint16(mVal) / 255)
			dst.SetNRGBA(x, y, px)
		}
	}
	return dst, nil
}

func openU2NetSession(modelPath string, inTensor, outTensor ort.Value) (*ort.AdvancedSession, error) {
	candidates := [][2]string{
		{"input.1", "d0"},
		{"input", "output"},
		{"input.1", "1959"},
	}
	var lastErr error
	for _, pair := range candidates {
		sess, err := ort.NewAdvancedSession(
			modelPath,
			[]string{pair[0]},
			[]string{pair[1]},
			[]ort.Value{inTensor},
			[]ort.Value{outTensor},
			nil,
		)
		if err == nil {
			return sess, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("open U2-Net session: %w", lastErr)
}
