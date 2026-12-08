package imgproc

import (
	"fmt"
)

func selectSegmentationIO(rawInputs, outputs []onnxTensorMeta, initializers map[string]struct{}) (onnxModelIOSpec, error) {
	var inputs []onnxTensorMeta
	for _, in := range rawInputs {
		if in.Name == "" {
			continue
		}
		if _, isInit := initializers[in.Name]; isInit {
			continue
		}
		inputs = append(inputs, in)
	}
	var validOutputs []onnxTensorMeta
	for _, out := range outputs {
		if out.Name != "" {
			validOutputs = append(validOutputs, out)
		}
	}
	if len(inputs) == 0 || len(validOutputs) == 0 {
		return onnxModelIOSpec{}, fmt.Errorf("%w: model missing input or output tensors", ErrInvalidAIModel)
	}

	in := inputs[0]
	for _, cand := range inputs {
		if (cand.ElemType == 0 || cand.ElemType == onnxElemTypeFloat) && (len(cand.Dims) == 0 || len(cand.Dims) == 4) {
			in = cand
			break
		}
	}
	if in.ElemType != 0 && in.ElemType != onnxElemTypeFloat {
		return onnxModelIOSpec{}, fmt.Errorf("%w: unsupported input element type %d", ErrInvalidAIModel, in.ElemType)
	}

	inH, inW := u2netSize, u2netSize
	switch len(in.Dims) {
	case 0:
	case 4:
		if (in.Dims[0] > 0 && in.Dims[0] != 1) || (in.Dims[1] > 0 && in.Dims[1] != 3) {
			return onnxModelIOSpec{}, fmt.Errorf("%w: expected NCHW [1,3,H,W] input, got %v", ErrInvalidAIModel, in.Dims)
		}
		var err error
		inH, inW, err = resolveHWDims(in.Dims[2], in.Dims[3], u2netSize, u2netSize)
		if err != nil {
			return onnxModelIOSpec{}, err
		}
	default:
		return onnxModelIOSpec{}, fmt.Errorf("%w: expected 4D NCHW input, got %dD", ErrInvalidAIModel, len(in.Dims))
	}

	out := validOutputs[0]
	if out.ElemType != 0 && out.ElemType != onnxElemTypeFloat {
		return onnxModelIOSpec{}, fmt.Errorf("%w: unsupported output element type %d", ErrInvalidAIModel, out.ElemType)
	}

	outRank := 4
	outH, outW := inH, inW
	switch len(out.Dims) {
	case 0:
	case 4:
		if (out.Dims[0] > 0 && out.Dims[0] != 1) || (out.Dims[1] > 0 && out.Dims[1] != 1) {
			return onnxModelIOSpec{}, fmt.Errorf("%w: expected [1,1,H,W] output, got %v", ErrInvalidAIModel, out.Dims)
		}
		var err error
		outH, outW, err = resolveHWDims(out.Dims[2], out.Dims[3], inH, inW)
		if err != nil {
			return onnxModelIOSpec{}, err
		}
		outRank = 4
	case 3:
		if out.Dims[0] > 0 && out.Dims[0] != 1 {
			return onnxModelIOSpec{}, fmt.Errorf("%w: expected [1,H,W] output, got %v", ErrInvalidAIModel, out.Dims)
		}
		var err error
		outH, outW, err = resolveHWDims(out.Dims[1], out.Dims[2], inH, inW)
		if err != nil {
			return onnxModelIOSpec{}, err
		}
		outRank = 3
	default:
		return onnxModelIOSpec{}, fmt.Errorf("%w: expected 3D or 4D output, got %dD", ErrInvalidAIModel, len(out.Dims))
	}

	return onnxModelIOSpec{
		InputName:  in.Name,
		OutputName: out.Name,
		InputW:     inW,
		InputH:     inH,
		OutputW:    outW,
		OutputH:    outH,
		OutputRank: outRank,
	}, nil
}

func resolveHWDims(h, w int64, defaultH, defaultW int) (int, int, error) {
	if h <= 0 && w <= 0 {
		return defaultH, defaultW, nil
	}
	if h > 0 && w <= 0 {
		w = h
	} else if w > 0 && h <= 0 {
		h = w
	}
	if h < minAISide || h > maxAISide || w < minAISide || w > maxAISide {
		return 0, 0, fmt.Errorf("%w: unsupported spatial dimensions %dx%d", ErrInvalidAIModel, w, h)
	}
	return int(h), int(w), nil
}

func selectInpaintIO(rawInputs, outputs []onnxTensorMeta, initializers map[string]struct{}) (onnxInpaintIOSpec, error) {
	const defaultInpaintSide = 512
	var inputs []onnxTensorMeta
	for _, in := range rawInputs {
		if in.Name == "" {
			continue
		}
		if _, isInit := initializers[in.Name]; isInit {
			continue
		}
		if in.ElemType != 0 && in.ElemType != onnxElemTypeFloat && in.ElemType != onnxElemTypeUint8 {
			return onnxInpaintIOSpec{}, fmt.Errorf("%w: unsupported input %q element type %d (requires float32 or uint8)", ErrInvalidAIModel, in.Name, in.ElemType)
		}
		inputs = append(inputs, in)
	}
	var validOutputs []onnxTensorMeta
	for _, out := range outputs {
		if out.Name != "" {
			validOutputs = append(validOutputs, out)
		}
	}
	if len(inputs) == 0 || len(validOutputs) == 0 {
		return onnxInpaintIOSpec{}, fmt.Errorf("%w: model missing input or output tensors", ErrInvalidAIModel)
	}
	out := validOutputs[0]
	if out.ElemType != 0 && out.ElemType != onnxElemTypeFloat && out.ElemType != onnxElemTypeUint8 {
		return onnxInpaintIOSpec{}, fmt.Errorf("%w: unsupported output element type %d (requires float32 or uint8)", ErrInvalidAIModel, out.ElemType)
	}

	if len(inputs) >= 2 {
		var imgIn, maskIn onnxTensorMeta
		foundImg, foundMask := false, false
		for _, in := range inputs {
			if len(in.Dims) != 4 {
				continue
			}
			if in.Dims[1] == 3 && !foundImg {
				imgIn, foundImg = in, true
			} else if in.Dims[1] == 1 && !foundMask {
				maskIn, foundMask = in, true
			}
		}
		if !foundImg && !foundMask && len(inputs) == 2 {
			imgIn, maskIn = inputs[0], inputs[1]
			foundImg, foundMask = true, true
		}
		if !foundImg || !foundMask {
			return onnxInpaintIOSpec{}, fmt.Errorf("%w: expected 3-ch image and 1-ch mask inputs", ErrInvalidAIModel)
		}
		inH, inW := defaultInpaintSide, defaultInpaintSide
		if len(imgIn.Dims) == 4 {
			if (imgIn.Dims[0] > 0 && imgIn.Dims[0] != 1) || (imgIn.Dims[1] > 0 && imgIn.Dims[1] != 3) {
				return onnxInpaintIOSpec{}, fmt.Errorf("%w: expected [1,3,H,W] image input, got %v", ErrInvalidAIModel, imgIn.Dims)
			}
			var err error
			inH, inW, err = resolveHWDims(imgIn.Dims[2], imgIn.Dims[3], defaultInpaintSide, defaultInpaintSide)
			if err != nil {
				return onnxInpaintIOSpec{}, err
			}
		}
		if len(maskIn.Dims) == 4 {
			if (maskIn.Dims[0] > 0 && maskIn.Dims[0] != 1) || (maskIn.Dims[1] > 0 && maskIn.Dims[1] != 1) {
				return onnxInpaintIOSpec{}, fmt.Errorf("%w: expected [1,1,H,W] mask input, got %v", ErrInvalidAIModel, maskIn.Dims)
			}
			mH, mW, err := resolveHWDims(maskIn.Dims[2], maskIn.Dims[3], inH, inW)
			if err != nil {
				return onnxInpaintIOSpec{}, err
			}
			if mH != inH || mW != inW {
				return onnxInpaintIOSpec{}, fmt.Errorf("%w: mask dims %dx%d mismatch image dims %dx%d", ErrInvalidAIModel, mW, mH, inW, inH)
			}
		}
		outH, outW := inH, inW
		if len(out.Dims) == 4 {
			if (out.Dims[0] > 0 && out.Dims[0] != 1) || (out.Dims[1] > 0 && out.Dims[1] != 3) {
				return onnxInpaintIOSpec{}, fmt.Errorf("%w: expected [1,3,H,W] output, got %v", ErrInvalidAIModel, out.Dims)
			}
			var err error
			outH, outW, err = resolveHWDims(out.Dims[2], out.Dims[3], inH, inW)
			if err != nil {
				return onnxInpaintIOSpec{}, err
			}
		}
		return onnxInpaintIOSpec{
			Schema:         inpaintSchemaDualNCHW,
			ImageInputName: imgIn.Name,
			MaskInputName:  maskIn.Name,
			OutputName:     out.Name,
			ImageElemType:  elemTypeOrFloat(imgIn.ElemType),
			MaskElemType:   elemTypeOrFloat(maskIn.ElemType),
			OutputElemType: elemTypeOrFloat(out.ElemType),
			InputW:         inW,
			InputH:         inH,
			OutputW:        outW,
			OutputH:        outH,
		}, nil
	}

	// Single 4-channel packed input (e.g. MI-GAN float32 [1,4,H,W] or [1,H,W,4]).
	in := inputs[0]
	if in.ElemType == onnxElemTypeUint8 || out.ElemType == onnxElemTypeUint8 {
		return onnxInpaintIOSpec{}, fmt.Errorf("%w: packed 4-channel inpaint model requires float32", ErrInvalidAIModel)
	}
	if len(in.Dims) != 4 {
		return onnxInpaintIOSpec{}, fmt.Errorf("%w: expected 4D packed input, got %dD", ErrInvalidAIModel, len(in.Dims))
	}
	if in.Dims[0] > 0 && in.Dims[0] != 1 {
		return onnxInpaintIOSpec{}, fmt.Errorf("%w: expected batch size 1, got %d", ErrInvalidAIModel, in.Dims[0])
	}
	switch {
	case in.Dims[1] == 4:
		inH, inW, err := resolveHWDims(in.Dims[2], in.Dims[3], defaultInpaintSide, defaultInpaintSide)
		if err != nil {
			return onnxInpaintIOSpec{}, err
		}
		outH, outW := inH, inW
		if len(out.Dims) == 4 {
			if (out.Dims[0] > 0 && out.Dims[0] != 1) || (out.Dims[1] > 0 && out.Dims[1] != 3) {
				return onnxInpaintIOSpec{}, fmt.Errorf("%w: expected [1,3,H,W] output, got %v", ErrInvalidAIModel, out.Dims)
			}
			if outH, outW, err = resolveHWDims(out.Dims[2], out.Dims[3], inH, inW); err != nil {
				return onnxInpaintIOSpec{}, err
			}
		}
		return onnxInpaintIOSpec{
			Schema:         inpaintSchemaPacked4ChNCHW,
			ImageInputName: in.Name,
			OutputName:     out.Name,
			ImageElemType:  onnxElemTypeFloat,
			OutputElemType: onnxElemTypeFloat,
			InputW:         inW,
			InputH:         inH,
			OutputW:        outW,
			OutputH:        outH,
		}, nil
	case in.Dims[3] == 4:
		inH, inW, err := resolveHWDims(in.Dims[1], in.Dims[2], defaultInpaintSide, defaultInpaintSide)
		if err != nil {
			return onnxInpaintIOSpec{}, err
		}
		outH, outW := inH, inW
		if len(out.Dims) == 4 {
			if (out.Dims[0] > 0 && out.Dims[0] != 1) || (out.Dims[3] > 0 && out.Dims[3] != 3) {
				return onnxInpaintIOSpec{}, fmt.Errorf("%w: expected [1,H,W,3] output, got %v", ErrInvalidAIModel, out.Dims)
			}
			if outH, outW, err = resolveHWDims(out.Dims[1], out.Dims[2], inH, inW); err != nil {
				return onnxInpaintIOSpec{}, err
			}
		}
		return onnxInpaintIOSpec{
			Schema:         inpaintSchemaPacked4ChNHWC,
			ImageInputName: in.Name,
			OutputName:     out.Name,
			ImageElemType:  onnxElemTypeFloat,
			OutputElemType: onnxElemTypeFloat,
			InputW:         inW,
			InputH:         inH,
			OutputW:        outW,
			OutputH:        outH,
		}, nil
	default:
		return onnxInpaintIOSpec{}, fmt.Errorf("%w: expected 4-channel packed input, got %v", ErrInvalidAIModel, in.Dims)
	}
}
