package imgproc

import (
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"sync"

	"github.com/amikos-tech/pure-onnx/ort"
	"github.com/disintegration/imaging"
)

const u2netSize = 320

var (
	ortInitMu    sync.Mutex
	ortInitReady bool
	ortInitPath  string
	ortInitSize  int64
	ortInitMod   int64

	u2netMu    sync.Mutex
	u2netCache *u2netCachedSession
)

type u2netCachedSession struct {
	modelPath   string
	modelSize   int64
	modelMod    int64
	runtimePath string
	runtimeSize int64
	runtimeMod  int64
	ioSpec      onnxModelIOSpec
	inData      []float32
	outData     []float32
	inTensor    *ort.Tensor[float32]
	outTensor   *ort.Tensor[float32]
	sess        *ort.AdvancedSession
}

func (c *u2netCachedSession) destroy() {
	if c == nil {
		return
	}
	if c.sess != nil {
		_ = c.sess.Destroy()
		c.sess = nil
	}
	if c.inTensor != nil {
		_ = c.inTensor.Destroy()
		c.inTensor = nil
	}
	if c.outTensor != nil {
		_ = c.outTensor.Destroy()
		c.outTensor = nil
	}
}

// CloseAISession releases cached ONNX sessions (U2-Net and Inpaint) and pinned tensors.
func CloseAISession() {
	u2netMu.Lock()
	if u2netCache != nil {
		u2netCache.destroy()
		u2netCache = nil
	}
	u2netMu.Unlock()
	closeInpaintSession()
}

func ensureORTLocked(runtimePath string, runtimeSize, runtimeMod int64) error {
	ortInitMu.Lock()
	defer ortInitMu.Unlock()
	if ortInitReady && (runtimePath == "" || (ortInitPath == runtimePath && ortInitSize == runtimeSize && ortInitMod == runtimeMod)) {
		return nil
	}
	if ortInitReady {
		if u2netCache != nil {
			u2netCache.destroy()
			u2netCache = nil
		}
		closeInpaintSession()
		_ = ort.DestroyEnvironment()
		ortInitReady = false
		ortInitPath = ""
		ortInitSize = 0
		ortInitMod = 0
	}
	if err := ort.SetSharedLibraryPath(runtimePath); err != nil {
		return err
	}
	if err := ort.InitializeEnvironment(); err != nil {
		return err
	}
	ortInitReady = true
	ortInitPath = runtimePath
	ortInitSize = runtimeSize
	ortInitMod = runtimeMod
	return nil
}

func resolveAIModelIO(modelPath string, modelSize, modelMod int64, runtimePath string, runtimeSize, runtimeMod int64) (onnxModelIOSpec, error) {
	u2netMu.Lock()
	if u2netCache != nil &&
		u2netCache.modelPath == modelPath &&
		u2netCache.modelSize == modelSize &&
		u2netCache.modelMod == modelMod &&
		u2netCache.runtimePath == runtimePath &&
		u2netCache.runtimeSize == runtimeSize &&
		u2netCache.runtimeMod == runtimeMod {
		spec := u2netCache.ioSpec
		u2netMu.Unlock()
		return spec, nil
	}
	u2netMu.Unlock()
	return inspectONNXModelIO(modelPath)
}

func getOrOpenU2NetSessionLocked(
	modelPath string, modelSize, modelMod int64,
	runtimePath string, runtimeSize, runtimeMod int64,
	ioSpec onnxModelIOSpec,
) (*u2netCachedSession, error) {
	if u2netCache != nil &&
		u2netCache.modelPath == modelPath &&
		u2netCache.modelSize == modelSize &&
		u2netCache.modelMod == modelMod &&
		u2netCache.runtimePath == runtimePath &&
		u2netCache.runtimeSize == runtimeSize &&
		u2netCache.runtimeMod == runtimeMod {
		return u2netCache, nil
	}
	if u2netCache != nil {
		u2netCache.destroy()
		u2netCache = nil
	}

	inData := make([]float32, 1*3*ioSpec.InputH*ioSpec.InputW)
	inTensor, err := ort.NewTensor(ort.NewShape(1, 3, int64(ioSpec.InputH), int64(ioSpec.InputW)), inData)
	if err != nil {
		return nil, err
	}
	outData := make([]float32, ioSpec.OutputH*ioSpec.OutputW)
	outShape := ort.NewShape(1, 1, int64(ioSpec.OutputH), int64(ioSpec.OutputW))
	if ioSpec.OutputRank == 3 {
		outShape = ort.NewShape(1, int64(ioSpec.OutputH), int64(ioSpec.OutputW))
	}
	outTensor, err := ort.NewTensor(outShape, outData)
	if err != nil {
		_ = inTensor.Destroy()
		return nil, err
	}
	sess, err := openU2NetSession(modelPath, ioSpec, inTensor, outTensor)
	if err != nil {
		_ = outTensor.Destroy()
		_ = inTensor.Destroy()
		return nil, err
	}
	u2netCache = &u2netCachedSession{
		modelPath:   modelPath,
		modelSize:   modelSize,
		modelMod:    modelMod,
		runtimePath: runtimePath,
		runtimeSize: runtimeSize,
		runtimeMod:  runtimeMod,
		ioSpec:      ioSpec,
		inData:      inData,
		outData:     outData,
		inTensor:    inTensor,
		outTensor:   outTensor,
		sess:        sess,
	}
	return u2netCache, nil
}

// fillU2NetInputNCHW populates NCHW float32 tensor data from straight-alpha NRGBA pixels.
func fillU2NetInputNCHW(resized *image.NRGBA, nchw []float32) {
	mean := [3]float32{0.485, 0.456, 0.406}
	std := [3]float32{0.229, 0.224, 0.225}
	rb := resized.Bounds()
	w, h := rb.Dx(), rb.Dy()
	plane := w * h
	if w <= 0 || h <= 0 || len(nchw) < 3*plane {
		return
	}
	const inv255 = float32(1.0 / 255.0)

	for y := 0; y < h; y++ {
		rowOff := (rb.Min.Y + y - resized.Rect.Min.Y) * resized.Stride
		rowBase := y * w
		for x := 0; x < w; x++ {
			off := rowOff + (rb.Min.X+x-resized.Rect.Min.X)*4
			idx := rowBase + x
			nchw[idx] = (float32(resized.Pix[off])*inv255 - mean[0]) / std[0]
			nchw[plane+idx] = (float32(resized.Pix[off+1])*inv255 - mean[1]) / std[1]
			nchw[2*plane+idx] = (float32(resized.Pix[off+2])*inv255 - mean[2]) / std[2]
		}
	}
}

// applySaliencyMaskBilinear applies a low-res grayscale saliency mask onto src
// using bilinear sampling directly on dst.Pix without allocating a full-res mask buffer.
func applySaliencyMaskBilinear(ctx context.Context, src image.Image, mask []uint8, maskW, maskH int, feather int) (*image.NRGBA, error) {
	dst := imageToNRGBACopy(src)
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || len(mask) < maskW*maskH || maskW <= 0 || maskH <= 0 {
		return dst, nil
	}

	xScale := float64(maskW-1) / float64(max(w-1, 1))
	yScale := float64(maskH-1) / float64(max(h-1, 1))
	_ = feather

	for y := 0; y < h; y++ {
		if y&63 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		fy := float64(y) * yScale
		y0 := int(fy)
		y1 := min(y0+1, maskH-1)
		wy := fy - float64(y0)
		wy0 := 1.0 - wy

		rowOff := y * dst.Stride
		mRow0 := y0 * maskW
		mRow1 := y1 * maskW
		for x := 0; x < w; x++ {
			fx := float64(x) * xScale
			x0 := int(fx)
			x1 := min(x0+1, maskW-1)
			wx := fx - float64(x0)

			v00 := float64(mask[mRow0+x0])
			v10 := float64(mask[mRow0+x1])
			v01 := float64(mask[mRow1+x0])
			v11 := float64(mask[mRow1+x1])

			top := v00*(1.0-wx) + v10*wx
			bot := v01*(1.0-wx) + v11*wx
			mVal := uint16(math.Round(top*wy0 + bot*wy))
			if mVal > 255 {
				mVal = 255
			}

			off := rowOff + x*4
			dst.Pix[off+3] = uint8((uint16(dst.Pix[off+3])*mVal + 127) / 255)
		}
	}
	return dst, nil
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
	effectiveDataDir := spec.DataDir
	if effectiveDataDir == "" {
		effectiveDataDir = dataDir
	}
	modelPath, runtimePath, err := ResolveAIModelPathsIn(spec.SharedToolsDir, effectiveDataDir, spec.ModelPath, spec.RuntimePath)
	if err != nil {
		return nil, err
	}
	modelSt, err := os.Stat(modelPath)
	if err != nil {
		return nil, ErrMissingAIModel
	}
	runtimeSt, err := os.Stat(runtimePath)
	if err != nil {
		return nil, ErrMissingAIModel
	}
	modelSize, modelMod := modelSt.Size(), modelSt.ModTime().UnixNano()
	runtimeSize, runtimeMod := runtimeSt.Size(), runtimeSt.ModTime().UnixNano()

	ioSpec, err := resolveAIModelIO(modelPath, modelSize, modelMod, runtimePath, runtimeSize, runtimeMod)
	if err != nil {
		return nil, err
	}

	b := src.Bounds()
	var resized *image.NRGBA
	if b.Dx() == ioSpec.InputW && b.Dy() == ioSpec.InputH {
		resized = imageToNRGBACopy(src)
	} else {
		resized = imaging.Resize(src, ioSpec.InputW, ioSpec.InputH, imaging.Linear)
	}

	mask := make([]uint8, ioSpec.OutputW*ioSpec.OutputH)

	u2netMu.Lock()
	if err := ensureORTLocked(runtimePath, runtimeSize, runtimeMod); err != nil {
		u2netMu.Unlock()
		return nil, fmt.Errorf("init ONNX runtime: %w", err)
	}
	cached, err := getOrOpenU2NetSessionLocked(modelPath, modelSize, modelMod, runtimePath, runtimeSize, runtimeMod, ioSpec)
	if err != nil {
		u2netMu.Unlock()
		return nil, err
	}
	fillU2NetInputNCHW(resized, cached.inData)
	if err := cached.sess.Run(); err != nil {
		if u2netCache == cached {
			u2netCache.destroy()
			u2netCache = nil
		}
		u2netMu.Unlock()
		return nil, fmt.Errorf("ONNX inference: %w", err)
	}
	outData := cached.outData
	if len(outData) > 0 {
		var minV, maxV float32
		hasFinite := false
		for _, v := range outData {
			f64 := float64(v)
			if math.IsNaN(f64) || math.IsInf(f64, 0) {
				continue
			}
			if !hasFinite {
				minV, maxV = v, v
				hasFinite = true
				continue
			}
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
		}
		if hasFinite {
			span := maxV - minV
			if span < 1e-6 {
				span = 1
			}
			for i, v := range outData {
				f64 := float64(v)
				if math.IsNaN(f64) || math.IsInf(f64, 0) {
					mask[i] = 0
					continue
				}
				norm := float64(v-minV) / float64(span)
				if norm < 0 {
					norm = 0
				} else if norm > 1 {
					norm = 1
				}
				mask[i] = uint8(math.Round(norm * 255))
			}
		}
	}
	u2netMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return applySaliencyMaskBilinear(ctx, src, mask, ioSpec.OutputW, ioSpec.OutputH, spec.Feather)
}

func openU2NetSession(modelPath string, ioSpec onnxModelIOSpec, inTensor, outTensor ort.Value) (*ort.AdvancedSession, error) {
	sess, err := ort.NewAdvancedSession(
		modelPath,
		[]string{ioSpec.InputName},
		[]string{ioSpec.OutputName},
		[]ort.Value{inTensor},
		[]ort.Value{outTensor},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("open U2-Net session: %w", err)
	}
	return sess, nil
}
