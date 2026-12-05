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
	"github.com/seiortech/mtools-sdk/pluginapi"
)

var (
	inpaintMu    sync.Mutex
	inpaintCache *inpaintCachedSession
)

type inpaintCachedSession struct {
	modelPath        string
	adaptedModelPath string
	modelSize        int64
	modelMod         int64
	runtimePath      string
	runtimeSize      int64
	runtimeMod       int64
	ioSpec           onnxInpaintIOSpec
	inImgData        []float32
	inMaskData       []float32
	outData          []float32
	inImgTensor      *ort.Tensor[float32]
	inMaskTens       *ort.Tensor[float32]
	outTensor        *ort.Tensor[float32]
	sess             *ort.AdvancedSession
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
	if c.adaptedModelPath != "" {
		_ = os.Remove(c.adaptedModelPath)
		c.adaptedModelPath = ""
	}
}

// closeInpaintSessionLocked must be called with ortMu.Lock() held.
func closeInpaintSessionLocked() {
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

	sessionModelPath := modelPath
	sessionSpec := ioSpec
	var adaptedPath string
	if ioSpec.needsUint8Adapter() {
		tmp, err := os.CreateTemp("", "mtools-inpaint-f32-*.onnx")
		if err != nil {
			return nil, fmt.Errorf("create adapted inpaint model temp file: %w", err)
		}
		adaptedPath = tmp.Name()
		_ = tmp.Close()
		wrappedSpec, err := wrapONNXInpaintUint8ToFloat32(modelPath, adaptedPath, ioSpec)
		if err != nil {
			_ = os.Remove(adaptedPath)
			return nil, err
		}
		sessionModelPath = adaptedPath
		sessionSpec = wrappedSpec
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

	switch sessionSpec.Schema {
	case inpaintSchemaDualNCHW:
		inImgData = make([]float32, 3*sessionSpec.InputH*sessionSpec.InputW)
		inImgTensor, err = ort.NewTensor(ort.NewShape(1, 3, int64(sessionSpec.InputH), int64(sessionSpec.InputW)), inImgData)
		if err != nil {
			if adaptedPath != "" {
				_ = os.Remove(adaptedPath)
			}
			return nil, err
		}
		inMaskData = make([]float32, sessionSpec.InputH*sessionSpec.InputW)
		inMaskTens, err = ort.NewTensor(ort.NewShape(1, 1, int64(sessionSpec.InputH), int64(sessionSpec.InputW)), inMaskData)
		if err != nil {
			_ = inImgTensor.Destroy()
			if adaptedPath != "" {
				_ = os.Remove(adaptedPath)
			}
			return nil, err
		}
		inNames = []string{sessionSpec.ImageInputName, sessionSpec.MaskInputName}
		inVals = []ort.Value{inImgTensor, inMaskTens}
		outShape = ort.NewShape(1, 3, int64(sessionSpec.OutputH), int64(sessionSpec.OutputW))

	case inpaintSchemaPacked4ChNCHW:
		inImgData = make([]float32, 4*sessionSpec.InputH*sessionSpec.InputW)
		inImgTensor, err = ort.NewTensor(ort.NewShape(1, 4, int64(sessionSpec.InputH), int64(sessionSpec.InputW)), inImgData)
		if err != nil {
			if adaptedPath != "" {
				_ = os.Remove(adaptedPath)
			}
			return nil, err
		}
		inNames = []string{sessionSpec.ImageInputName}
		inVals = []ort.Value{inImgTensor}
		outShape = ort.NewShape(1, 3, int64(sessionSpec.OutputH), int64(sessionSpec.OutputW))

	case inpaintSchemaPacked4ChNHWC:
		inImgData = make([]float32, sessionSpec.InputH*sessionSpec.InputW*4)
		inImgTensor, err = ort.NewTensor(ort.NewShape(1, int64(sessionSpec.InputH), int64(sessionSpec.InputW), 4), inImgData)
		if err != nil {
			if adaptedPath != "" {
				_ = os.Remove(adaptedPath)
			}
			return nil, err
		}
		inNames = []string{sessionSpec.ImageInputName}
		inVals = []ort.Value{inImgTensor}
		outShape = ort.NewShape(1, int64(sessionSpec.OutputH), int64(sessionSpec.OutputW), 3)

	default:
		if adaptedPath != "" {
			_ = os.Remove(adaptedPath)
		}
		return nil, ErrInvalidAIModel
	}

	outData := make([]float32, 3*sessionSpec.OutputH*sessionSpec.OutputW)
	outTensor, err := ort.NewTensor(outShape, outData)
	if err != nil {
		if inMaskTens != nil {
			_ = inMaskTens.Destroy()
		}
		_ = inImgTensor.Destroy()
		if adaptedPath != "" {
			_ = os.Remove(adaptedPath)
		}
		return nil, err
	}

	sess, err := ort.NewAdvancedSession(
		sessionModelPath,
		inNames,
		[]string{sessionSpec.OutputName},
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
		if adaptedPath != "" {
			_ = os.Remove(adaptedPath)
		}
		return nil, fmt.Errorf("open inpaint session: %w", err)
	}
	if adaptedPath != "" {
		if remErr := os.Remove(adaptedPath); remErr == nil || os.IsNotExist(remErr) {
			adaptedPath = ""
		}
	}

	inpaintCache = &inpaintCachedSession{
		modelPath:        modelPath,
		adaptedModelPath: adaptedPath,
		modelSize:        modelSize,
		modelMod:         modelMod,
		runtimePath:      runtimePath,
		runtimeSize:      runtimeSize,
		runtimeMod:       runtimeMod,
		ioSpec:           ioSpec,
		inImgData:        inImgData,
		inMaskData:       inMaskData,
		outData:          outData,
		inImgTensor:      inImgTensor,
		inMaskTens:       inMaskTens,
		outTensor:        outTensor,
		sess:             sess,
	}
	return inpaintCache, nil
}

// InpaintAI performs context-cropped ONNX AI inpainting (LaMa float32 or MI-GAN uint8 via
// streaming Cast boundary adapter) via pure-onnx and composites only the masked region back
// onto src with feathered edges so unmasked pixels remain full-res.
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

	// Compute context-cropped region centered on mask bbox, reflection-padded to square
	// so non-square edge crops never distort aspect ratio at 512x512.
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

	sqSide := max(cropW, cropH)
	cropImg := imaging.Crop(dst, image.Rect(cropX0, cropY0, cropX0+cropW, cropY0+cropH))
	sqImg := reflectPadToSquare(cropImg, sqSide)
	resizedImg := imaging.Resize(sqImg, ioSpec.InputW, ioSpec.InputH, imaging.Linear)
	resizedMask := resizeMaskPool(mask, w, h, cropX0, cropY0, cropW, cropH, sqSide, ioSpec.InputW, ioSpec.InputH)

	if err := ensureORT(ctx, runtimePath, runtimeSize, runtimeMod); err != nil {
		return nil, fmt.Errorf("init ONNX runtime: %w", err)
	}

	ortMu.RLock()
	defer ortMu.RUnlock()
	if !ortInitReady {
		return nil, fmt.Errorf("ONNX runtime unavailable after reload")
	}

	inpaintMu.Lock()
	defer inpaintMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cached, err := getOrOpenInpaintSessionLocked(modelPath, modelSize, modelMod, runtimePath, runtimeSize, runtimeMod, ioSpec)
	if err != nil {
		return nil, err
	}

	fillInpaintInputs(resizedImg, resizedMask, ioSpec, cached.inImgData, cached.inMaskData)
	if err := cached.sess.Run(); err != nil {
		if inpaintCache == cached {
			inpaintCache.destroy()
			inpaintCache = nil
		}
		pluginapi.LoggerFromContext(ctx).Error("ONNX inpaint inference failed", "component", "onnx", "error", pluginapi.RedactString(err.Error()))
		return nil, fmt.Errorf("ONNX inpaint inference: %w", err)
	}
	patchOut := decodeInpaintOutput(cached.outData, ioSpec)

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	restoredSq := imaging.Resize(patchOut, sqSide, sqSide, imaging.CatmullRom)
	// Inward-only feathered blend inside the mask so unmasked pixels stay 100% bit-exact.
	innerFeather := computeInwardMaskFeather(mask, w, h, cropX0, cropY0, cropW, cropH, 3)
	for ly := 0; ly < cropH; ly++ {
		gy := cropY0 + ly
		mRow := gy * w
		dstRow := gy * dst.Stride
		srcRow := ly * restoredSq.Stride
		fRow := ly * cropW
		for lx := 0; lx < cropW; lx++ {
			gx := cropX0 + lx
			if mask[mRow+gx] <= 127 {
				continue
			}
			do := dstRow + gx*4
			so := srcRow + lx*4
			alpha := innerFeather[fRow+lx]
			if alpha >= 255 {
				dst.Pix[do] = restoredSq.Pix[so]
				dst.Pix[do+1] = restoredSq.Pix[so+1]
				dst.Pix[do+2] = restoredSq.Pix[so+2]
				dst.Pix[do+3] = 255
			} else if alpha > 0 {
				a := uint16(alpha)
				inv := 255 - a
				dst.Pix[do] = uint8((uint16(restoredSq.Pix[so])*a + uint16(dst.Pix[do])*inv + 127) / 255)
				dst.Pix[do+1] = uint8((uint16(restoredSq.Pix[so+1])*a + uint16(dst.Pix[do+1])*inv + 127) / 255)
				dst.Pix[do+2] = uint8((uint16(restoredSq.Pix[so+2])*a + uint16(dst.Pix[do+2])*inv + 127) / 255)
				dst.Pix[do+3] = 255
			}
		}
	}
	return dst, nil
}

func reflectPadToSquare(src *image.NRGBA, sqSide int) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == sqSide && h == sqSide {
		return src
	}
	sq := image.NewNRGBA(image.Rect(0, 0, sqSide, sqSide))
	for y := 0; y < sqSide; y++ {
		sy := y
		if sy >= h {
			sy = max(0, 2*h-1-sy)
			if sy >= h {
				sy = h - 1
			}
		}
		sRow := (b.Min.Y + sy - src.Rect.Min.Y) * src.Stride
		dRow := y * sq.Stride
		for x := 0; x < sqSide; x++ {
			sx := x
			if sx >= w {
				sx = max(0, 2*w-1-sx)
				if sx >= w {
					sx = w - 1
				}
			}
			so := sRow + (b.Min.X+sx-src.Rect.Min.X)*4
			do := dRow + x*4
			copy(sq.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return sq
}

func computeInwardMaskFeather(mask []uint8, imgW, imgH, x0, y0, cw, ch, radius int) []uint8 {
	out := make([]uint8, cw*ch)
	for ly := 0; ly < ch; ly++ {
		gy := y0 + ly
		for lx := 0; lx < cw; lx++ {
			gx := x0 + lx
			if mask[gy*imgW+gx] <= 127 {
				continue
			}
			minDist := radius + 1
			for dy := -radius; dy <= radius && minDist > 1; dy++ {
				ny := gy + dy
				for dx := -radius; dx <= radius; dx++ {
					nx := gx + dx
					if nx < 0 || nx >= imgW || ny < 0 || ny >= imgH || mask[ny*imgW+nx] <= 127 {
						d := max(absInt(dx), absInt(dy))
						if d < minDist {
							minDist = d
						}
					}
				}
			}
			if minDist > radius {
				out[ly*cw+lx] = 255
			} else {
				out[ly*cw+lx] = uint8(min(255, max(64, (minDist*255)/(radius+1))))
			}
		}
	}
	return out
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func resizeMaskPool(mask []uint8, imgW, imgH, cropX0, cropY0, cropW, cropH, sqSide, dstW, dstH int) []uint8 {
	out := make([]uint8, dstW*dstH)
	for y := 0; y < dstH; y++ {
		sy0 := cropY0 + (y*sqSide)/max(1, dstH)
		sy1 := cropY0 + max((y+1)*sqSide/max(1, dstH), (y*sqSide)/max(1, dstH)+1)
		if sy0 >= cropY0+cropH {
			continue
		}
		if sy1 > min(imgH, cropY0+cropH) {
			sy1 = min(imgH, cropY0+cropH)
		}
		dRow := y * dstW
		for x := 0; x < dstW; x++ {
			sx0 := cropX0 + (x*sqSide)/max(1, dstW)
			sx1 := cropX0 + max((x+1)*sqSide/max(1, dstW), (x*sqSide)/max(1, dstW)+1)
			if sx0 >= cropX0+cropW {
				continue
			}
			if sx1 > min(imgW, cropX0+cropW) {
				sx1 = min(imgW, cropX0+cropW)
			}
			hit := false
			for sy := sy0; sy < sy1 && !hit; sy++ {
				sRow := sy * imgW
				for sx := sx0; sx < sx1; sx++ {
					if mask[sRow+sx] > 127 {
						hit = true
						break
					}
				}
			}
			if hit {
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
		uint8Img := spec.ImageElemType == onnxElemTypeUint8
		uint8Mask := spec.MaskElemType == onnxElemTypeUint8
		for y := 0; y < h; y++ {
			rowOff := y * resized.Stride
			rowBase := y * w
			for x := 0; x < w; x++ {
				off := rowOff + x*4
				idx := rowBase + x
				if uint8Img {
					inImg[idx] = float32(resized.Pix[off])
					inImg[plane+idx] = float32(resized.Pix[off+1])
					inImg[2*plane+idx] = float32(resized.Pix[off+2])
				} else {
					inImg[idx] = float32(resized.Pix[off]) * inv255
					inImg[plane+idx] = float32(resized.Pix[off+1]) * inv255
					inImg[2*plane+idx] = float32(resized.Pix[off+2]) * inv255
				}
				if uint8Mask {
					// MI-GAN uint8 convention: 255 = keep, 0 = fill.
					if mask[idx] > 127 {
						inMask[idx] = 0.0
					} else {
						inMask[idx] = 255.0
					}
				} else {
					if mask[idx] > 127 {
						inMask[idx] = 1.0
					} else {
						inMask[idx] = 0.0
					}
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
	var minV, maxV float32
	hasFinite := false
	for _, v := range outData {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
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
	if !hasFinite {
		return dst
	}
	toByte := func(v float32) uint8 {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		var scaled float64
		// Check explicit uint8 output and [0..255] range BEFORE [-1..1] so dark uint8 outputs
		// or negative LaMa overshoots (e.g. -0.2..250) don't blow out.
		if spec.OutputElemType == onnxElemTypeUint8 {
			scaled = f
		} else if maxV > 1.5 {
			scaled = f
		} else if minV < -0.1 || spec.Schema == inpaintSchemaPacked4ChNCHW || spec.Schema == inpaintSchemaPacked4ChNHWC {
			scaled = (f + 1.0) * 127.5
		} else {
			scaled = f * 255.0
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
