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

var (
	inpaintMu    sync.Mutex
	inpaintCache *inpaintCachedSession
)

type inpaintCachedSession struct {
	modelPath   string
	modelSize   int64
	modelMod    int64
	runtimePath string
	runtimeSize int64
	runtimeMod  int64
	ioSpec      onnxInpaintIOSpec
	inImgData   []float32
	inMaskData  []float32
	outData     []float32
	inImgTensor *ort.Tensor[float32]
	inMaskTens  *ort.Tensor[float32]
	outTensor   *ort.Tensor[float32]
	sess        *ort.AdvancedSession
}

func (c *inpaintCachedSession) destroy() {
	if c == nil {
		return
	}
	if c.sess != nil {
		_ = c.sess.Destroy()
		c.sess = nil
	}
	if c.inImgTensor != nil {
		_ = c.inImgTensor.Destroy()
		c.inImgTensor = nil
	}
	if c.inMaskTens != nil {
		_ = c.inMaskTens.Destroy()
		c.inMaskTens = nil
	}
	if c.outTensor != nil {
		_ = c.outTensor.Destroy()
		c.outTensor = nil
	}
}

func closeInpaintSession() {
	inpaintMu.Lock()
	defer inpaintMu.Unlock()
	if inpaintCache != nil {
		inpaintCache.destroy()
		inpaintCache = nil
	}
}

func resolveInpaintModelIO(modelPath string, modelSize, modelMod int64, runtimePath string, runtimeSize, runtimeMod int64) (onnxInpaintIOSpec, error) {
	inpaintMu.Lock()
	if inpaintCache != nil &&
		inpaintCache.modelPath == modelPath &&
		inpaintCache.modelSize == modelSize &&
		inpaintCache.modelMod == modelMod &&
		inpaintCache.runtimePath == runtimePath &&
		inpaintCache.runtimeSize == runtimeSize &&
		inpaintCache.runtimeMod == runtimeMod {
		spec := inpaintCache.ioSpec
		inpaintMu.Unlock()
		return spec, nil
	}
	inpaintMu.Unlock()
	return inspectONNXInpaintIO(modelPath)
}

func getOrOpenInpaintSessionLocked(
	modelPath string, modelSize, modelMod int64,
	runtimePath string, runtimeSize, runtimeMod int64,
	ioSpec onnxInpaintIOSpec,
) (*inpaintCachedSession, error) {
	if inpaintCache != nil &&
		inpaintCache.modelPath == modelPath &&
		inpaintCache.modelSize == modelSize &&
		inpaintCache.modelMod == modelMod &&
		inpaintCache.runtimePath == runtimePath &&
		inpaintCache.runtimeSize == runtimeSize &&
		inpaintCache.runtimeMod == runtimeMod {
		return inpaintCache, nil
	}
	if inpaintCache != nil {
		inpaintCache.destroy()
		inpaintCache = nil
	}

	var (
		inImgData   []float32
		inMaskData  []float32
		inImgTensor *ort.Tensor[float32]
		inMaskTens  *ort.Tensor[float32]
		inNames     []string
		inVals      []ort.Value
		outShape    ort.Shape
		err         error
	)

	switch ioSpec.Schema {
	case inpaintSchemaDualNCHW:
		inImgData = make([]float32, 3*ioSpec.InputH*ioSpec.InputW)
		inImgTensor, err = ort.NewTensor(ort.NewShape(1, 3, int64(ioSpec.InputH), int64(ioSpec.InputW)), inImgData)
		if err != nil {
			return nil, err
		}
		inMaskData = make([]float32, ioSpec.InputH*ioSpec.InputW)
		inMaskTens, err = ort.NewTensor(ort.NewShape(1, 1, int64(ioSpec.InputH), int64(ioSpec.InputW)), inMaskData)
		if err != nil {
			_ = inImgTensor.Destroy()
			return nil, err
		}
		inNames = []string{ioSpec.ImageInputName, ioSpec.MaskInputName}
		inVals = []ort.Value{inImgTensor, inMaskTens}
		outShape = ort.NewShape(1, 3, int64(ioSpec.OutputH), int64(ioSpec.OutputW))

	case inpaintSchemaPacked4ChNCHW:
		inImgData = make([]float32, 4*ioSpec.InputH*ioSpec.InputW)
		inImgTensor, err = ort.NewTensor(ort.NewShape(1, 4, int64(ioSpec.InputH), int64(ioSpec.InputW)), inImgData)
		if err != nil {
			return nil, err
		}
		inNames = []string{ioSpec.ImageInputName}
		inVals = []ort.Value{inImgTensor}
		outShape = ort.NewShape(1, 3, int64(ioSpec.OutputH), int64(ioSpec.OutputW))

	case inpaintSchemaPacked4ChNHWC:
		inImgData = make([]float32, ioSpec.InputH*ioSpec.InputW*4)
		inImgTensor, err = ort.NewTensor(ort.NewShape(1, int64(ioSpec.InputH), int64(ioSpec.InputW), 4), inImgData)
		if err != nil {
			return nil, err
		}
		inNames = []string{ioSpec.ImageInputName}
		inVals = []ort.Value{inImgTensor}
		outShape = ort.NewShape(1, int64(ioSpec.OutputH), int64(ioSpec.OutputW), 3)

	default:
		return nil, ErrInvalidAIModel
	}

	outData := make([]float32, 3*ioSpec.OutputH*ioSpec.OutputW)
	outTensor, err := ort.NewTensor(outShape, outData)
	if err != nil {
		if inMaskTens != nil {
			_ = inMaskTens.Destroy()
		}
		_ = inImgTensor.Destroy()
		return nil, err
	}

	sess, err := ort.NewAdvancedSession(
		modelPath,
		inNames,
		[]string{ioSpec.OutputName},
		inVals,
		[]ort.Value{outTensor},
		nil,
	)
	if err != nil {
		_ = outTensor.Destroy()
		if inMaskTens != nil {
			_ = inMaskTens.Destroy()
		}
		_ = inImgTensor.Destroy()
		return nil, fmt.Errorf("open inpaint session: %w", err)
	}

	inpaintCache = &inpaintCachedSession{
		modelPath:   modelPath,
		modelSize:   modelSize,
		modelMod:    modelMod,
		runtimePath: runtimePath,
		runtimeSize: runtimeSize,
		runtimeMod:  runtimeMod,
		ioSpec:      ioSpec,
		inImgData:   inImgData,
		inMaskData:  inMaskData,
		outData:     outData,
		inImgTensor: inImgTensor,
		inMaskTens:  inMaskTens,
		outTensor:   outTensor,
		sess:        sess,
	}
	return inpaintCache, nil
}

// InpaintAI performs context-cropped ONNX AI inpainting (LaMa / float32 MI-GAN) via pure-onnx
// and composites only the masked region back onto src with feathered edges so unmasked pixels remain full-res.
func InpaintAI(ctx context.Context, src image.Image, mask []uint8, spec InpaintAISpec) (*image.NRGBA, error) {
	if src == nil {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dst := imageToNRGBACopy(src)
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	minX, minY, maxX, maxY, ok := maskBoundingBox(mask, w, h)
	if !ok {
		return nil, ErrEmptyMask
	}

	modelPath, runtimePath, err := ResolveInpaintModelPathsIn(spec.SharedToolsDir, spec.DataDir, spec.ModelPath, spec.RuntimePath)
	if err != nil {
		return nil, err
	}
	modelSt, err := os.Stat(modelPath)
	if err != nil {
		return nil, ErrMissingInpaintModel
	}
	runtimeSt, err := os.Stat(runtimePath)
	if err != nil {
		return nil, ErrMissingInpaintModel
	}
	modelSize, modelMod := modelSt.Size(), modelSt.ModTime().UnixNano()
	runtimeSize, runtimeMod := runtimeSt.Size(), runtimeSt.ModTime().UnixNano()

	ioSpec, err := resolveInpaintModelIO(modelPath, modelSize, modelMod, runtimePath, runtimeSize, runtimeMod)
	if err != nil {
		return nil, err
	}

	// Compute context-cropped square region centered on mask bbox.
	bw := maxX - minX + 1
	bh := maxY - minY + 1
	side := int(math.Round(max(float64(max(bw, bh))*2.2, float64(ioSpec.InputW))))
	side = min(side, max(w, h))
	cx := (minX + maxX) / 2
	cy := (minY + maxY) / 2
	cropX0 := clampIntLocal(cx-side/2, 0, max(0, w-side))
	cropY0 := clampIntLocal(cy-side/2, 0, max(0, h-side))
	cropW := min(side, w-cropX0)
	cropH := min(side, h-cropY0)

	cropImg := imaging.Crop(dst, image.Rect(cropX0, cropY0, cropX0+cropW, cropY0+cropH))
	resizedImg := imaging.Resize(cropImg, ioSpec.InputW, ioSpec.InputH, imaging.Linear)
	resizedMask := resizeMaskNearest(mask, w, h, cropX0, cropY0, cropW, cropH, ioSpec.InputW, ioSpec.InputH)

	inpaintMu.Lock()
	if err := ensureORTLocked(runtimePath, runtimeSize, runtimeMod); err != nil {
		inpaintMu.Unlock()
		return nil, fmt.Errorf("init ONNX runtime: %w", err)
	}
	cached, err := getOrOpenInpaintSessionLocked(modelPath, modelSize, modelMod, runtimePath, runtimeSize, runtimeMod, ioSpec)
	if err != nil {
		inpaintMu.Unlock()
		return nil, err
	}

	fillInpaintInputs(resizedImg, resizedMask, ioSpec, cached.inImgData, cached.inMaskData)
	if err := cached.sess.Run(); err != nil {
		if inpaintCache == cached {
			inpaintCache.destroy()
			inpaintCache = nil
		}
		inpaintMu.Unlock()
		return nil, fmt.Errorf("ONNX inpaint inference: %w", err)
	}
	patchOut := decodeInpaintOutput(cached.outData, ioSpec)
	inpaintMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	restoredCrop := imaging.Resize(patchOut, cropW, cropH, imaging.CatmullRom)
	// Feathered blend only inside the mask so unmasked pixels remain bit-exact.
	feather := dilateMask(mask, w, h, 2)
	for ly := 0; ly < cropH; ly++ {
		gy := cropY0 + ly
		mRow := gy * w
		dstRow := gy * dst.Stride
		srcRow := ly * restoredCrop.Stride
		for lx := 0; lx < cropW; lx++ {
			gx := cropX0 + lx
			do := dstRow + gx*4
			so := srcRow + lx*4
			if mask[mRow+gx] > 127 {
				dst.Pix[do] = restoredCrop.Pix[so]
				dst.Pix[do+1] = restoredCrop.Pix[so+1]
				dst.Pix[do+2] = restoredCrop.Pix[so+2]
			} else if feather[mRow+gx] > 127 {
				dst.Pix[do] = uint8((uint16(dst.Pix[do]) + uint16(restoredCrop.Pix[so])) / 2)
				dst.Pix[do+1] = uint8((uint16(dst.Pix[do+1]) + uint16(restoredCrop.Pix[so+1])) / 2)
				dst.Pix[do+2] = uint8((uint16(dst.Pix[do+2]) + uint16(restoredCrop.Pix[so+2])) / 2)
			}
		}
	}
	return dst, nil
}

func resizeMaskNearest(mask []uint8, imgW, imgH, cropX0, cropY0, cropW, cropH, dstW, dstH int) []uint8 {
	out := make([]uint8, dstW*dstH)
	for y := 0; y < dstH; y++ {
		sy := cropY0 + (y*cropH)/max(1, dstH)
		if sy >= imgH {
			sy = imgH - 1
		}
		sRow := sy * imgW
		dRow := y * dstW
		for x := 0; x < dstW; x++ {
			sx := cropX0 + (x*cropW)/max(1, dstW)
			if sx >= imgW {
				sx = imgW - 1
			}
			if mask[sRow+sx] > 127 {
				out[dRow+x] = 255
			}
		}
	}
	return out
}

func fillInpaintInputs(resized *image.NRGBA, mask []uint8, spec onnxInpaintIOSpec, inImg, inMask []float32) {
	w, h := spec.InputW, spec.InputH
	plane := w * h
	const inv255 = float32(1.0 / 255.0)
	const inv1275 = float32(1.0 / 127.5)

	switch spec.Schema {
	case inpaintSchemaDualNCHW:
		for y := 0; y < h; y++ {
			rowOff := y * resized.Stride
			rowBase := y * w
			for x := 0; x < w; x++ {
				off := rowOff + x*4
				idx := rowBase + x
				inImg[idx] = float32(resized.Pix[off]) * inv255
				inImg[plane+idx] = float32(resized.Pix[off+1]) * inv255
				inImg[2*plane+idx] = float32(resized.Pix[off+2]) * inv255
				if mask[idx] > 127 {
					inMask[idx] = 1.0
				} else {
					inMask[idx] = 0.0
				}
			}
		}
	case inpaintSchemaPacked4ChNCHW:
		for y := 0; y < h; y++ {
			rowOff := y * resized.Stride
			rowBase := y * w
			for x := 0; x < w; x++ {
				off := rowOff + x*4
				idx := rowBase + x
				keep := float32(1.0)
				if mask[idx] > 127 {
					keep = 0.0
				}
				inImg[idx] = keep - 0.5
				inImg[plane+idx] = (float32(resized.Pix[off])*inv1275 - 1.0) * keep
				inImg[2*plane+idx] = (float32(resized.Pix[off+1])*inv1275 - 1.0) * keep
				inImg[3*plane+idx] = (float32(resized.Pix[off+2])*inv1275 - 1.0) * keep
			}
		}
	case inpaintSchemaPacked4ChNHWC:
		for y := 0; y < h; y++ {
			rowOff := y * resized.Stride
			rowBase := y * w
			for x := 0; x < w; x++ {
				off := rowOff + x*4
				idx := rowBase + x
				base := idx * 4
				keep := float32(1.0)
				if mask[idx] > 127 {
					keep = 0.0
				}
				inImg[base] = keep - 0.5
				inImg[base+1] = (float32(resized.Pix[off])*inv1275 - 1.0) * keep
				inImg[base+2] = (float32(resized.Pix[off+1])*inv1275 - 1.0) * keep
				inImg[base+3] = (float32(resized.Pix[off+2])*inv1275 - 1.0) * keep
			}
		}
	}
}

func decodeInpaintOutput(outData []float32, spec onnxInpaintIOSpec) *image.NRGBA {
	w, h := spec.OutputW, spec.OutputH
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	if len(outData) < 3*w*h {
		return dst
	}
	minV, maxV := outData[0], outData[0]
	for _, v := range outData {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	toByte := func(v float32) uint8 {
		var scaled float64
		if minV < -0.1 {
			scaled = (float64(v) + 1.0) * 127.5
		} else if maxV <= 1.5 {
			scaled = float64(v) * 255.0
		} else {
			scaled = float64(v)
		}
		if scaled <= 0 {
			return 0
		}
		if scaled >= 255 {
			return 255
		}
		return uint8(math.Round(scaled))
	}

	plane := w * h
	if spec.Schema == inpaintSchemaPacked4ChNHWC {
		for y := 0; y < h; y++ {
			dRow := y * dst.Stride
			sRow := y * w * 3
			for x := 0; x < w; x++ {
				do := dRow + x*4
				so := sRow + x*3
				dst.Pix[do] = toByte(outData[so])
				dst.Pix[do+1] = toByte(outData[so+1])
				dst.Pix[do+2] = toByte(outData[so+2])
				dst.Pix[do+3] = 255
			}
		}
		return dst
	}

	for y := 0; y < h; y++ {
		dRow := y * dst.Stride
		rowBase := y * w
		for x := 0; x < w; x++ {
			do := dRow + x*4
			idx := rowBase + x
			dst.Pix[do] = toByte(outData[idx])
			dst.Pix[do+1] = toByte(outData[plane+idx])
			dst.Pix[do+2] = toByte(outData[2*plane+idx])
			dst.Pix[do+3] = 255
		}
	}
	return dst
}
