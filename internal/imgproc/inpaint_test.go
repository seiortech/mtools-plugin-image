package imgproc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeInpaintTestImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(40 + (x*140)/max(1, w)),
				G: uint8(110 + (y*80)/max(1, h)),
				B: 95,
				A: 255,
			})
		}
	}
	// Draw a bright red object in the center to erase.
	for y := h/2 - 8; y < h/2+8; y++ {
		for x := w/2 - 8; x < w/2+8; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 235, G: 30, B: 30, A: 255})
		}
	}
	return img
}

func TestBuildMaskSmartLoopAutoFill(t *testing.T) {
	// Closed circle of 16 points around center.
	pts := make([]PointNorm, 0, 17)
	for i := 0; i <= 16; i++ {
		ang := float64(i) * (2 * math.Pi / 16.0)
		pts = append(pts, PointNorm{
			X: 0.5 + 0.2*math.Cos(ang),
			Y: 0.5 + 0.2*math.Sin(ang),
		})
	}
	mask := BuildMaskFromStrokes(100, 100, []MaskStroke{{
		Points:       pts,
		DiameterFrac: 0.04,
	}}, true, 0)
	if len(mask) != 100*100 {
		t.Fatalf("unexpected mask len %d", len(mask))
	}
	// Center pixel (50,50) must be filled by smart loop auto-fill.
	if mask[50*100+50] != 255 {
		t.Fatalf("expected center pixel to be auto-filled in closed loop")
	}
	// Corner pixel (2,2) must remain 0.
	if mask[2*100+2] != 0 {
		t.Fatalf("expected corner pixel to remain unmasked")
	}

	// Eraser stroke subtracts from center.
	mask2 := BuildMaskFromStrokes(100, 100, []MaskStroke{
		{Points: pts, DiameterFrac: 0.04},
		{Points: []PointNorm{{X: 0.5, Y: 0.5}}, DiameterFrac: 0.1, Eraser: true},
	}, true, 0)
	if mask2[50*100+50] != 0 {
		t.Fatalf("expected eraser stroke to clear center pixel")
	}
}

func TestInpaintTeleaAndPatchMatchPreserveUnmasked(t *testing.T) {
	src := makeInpaintTestImage(96, 96)
	mask := make([]uint8, 96*96)
	for y := 40; y < 56; y++ {
		for x := 40; x < 56; x++ {
			mask[y*96+x] = 255
		}
	}

	for _, tc := range []struct {
		name string
		fn   func(context.Context, image.Image, []uint8) (*image.NRGBA, error)
	}{
		{"telea", func(ctx context.Context, img image.Image, m []uint8) (*image.NRGBA, error) {
			return InpaintTelea(ctx, img, m, 5)
		}},
		{"patchmatch", func(ctx context.Context, img image.Image, m []uint8) (*image.NRGBA, error) {
			return InpaintPatchMatch(ctx, img, m, 3)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.fn(context.Background(), src, mask)
			if err != nil {
				t.Fatalf("%s failed: %v", tc.name, err)
			}
			// Masked center should no longer be bright red (235,30,30).
			c := out.NRGBAAt(48, 48)
			if c.R > 200 && c.G < 60 {
				t.Fatalf("%s did not replace masked red object: got %+v", tc.name, c)
			}
			// Unmasked pixels must remain 100% bit-exact.
			for y := 0; y < 96; y++ {
				for x := 0; x < 96; x++ {
					if mask[y*96+x] == 0 {
						if out.NRGBAAt(x, y) != src.NRGBAAt(x, y) {
							t.Fatalf("%s modified unmasked pixel (%d,%d)", tc.name, x, y)
						}
					}
				}
			}
		})
	}

	// Empty mask returns ErrEmptyMask.
	if _, err := InpaintTelea(context.Background(), src, make([]uint8, 96*96), 5); !errors.Is(err, ErrEmptyMask) {
		t.Fatalf("expected ErrEmptyMask, got %v", err)
	}
	// Canceled context aborts cleanly.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := InpaintTelea(cctx, src, mask, 5); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func makePbValueInfo(name string, elemType int32, dims []int64) []byte {
	pbDims := make([]pbDim, len(dims))
	for i, d := range dims {
		pbDims[i] = pbDim{val: d}
	}
	return pbValueInfo(name, elemType, pbDims)
}

func makePbModel(inputs, outputs [][]byte) []byte {
	var graph []byte
	for _, in := range inputs {
		graph = append(graph, pbBytesField(11, in)...)
	}
	for _, out := range outputs {
		graph = append(graph, pbBytesField(12, out)...)
	}
	return pbModel(graph)
}

func TestInspectONNXInpaintIO(t *testing.T) {
	dir := t.TempDir()

	// 1. Dual NCHW (LaMa)
	lamaPath := filepath.Join(dir, "lama.onnx")
	lamaBytes := makePbModel(
		[][]byte{
			makePbValueInfo("image", onnxElemTypeFloat, []int64{1, 3, 512, 512}),
			makePbValueInfo("mask", onnxElemTypeFloat, []int64{1, 1, 512, 512}),
		},
		[][]byte{makePbValueInfo("output", onnxElemTypeFloat, []int64{1, 3, 512, 512})},
	)
	_ = os.WriteFile(lamaPath, lamaBytes, 0o644)
	spec, err := inspectONNXInpaintIO(lamaPath)
	if err != nil {
		t.Fatalf("expected valid LaMa ONNX, got %v", err)
	}
	if spec.Schema != inpaintSchemaDualNCHW || spec.ImageInputName != "image" || spec.MaskInputName != "mask" || spec.InputW != 512 {
		t.Fatalf("unexpected LaMa spec: %+v", spec)
	}

	// 2. Packed 4-ch NCHW (MI-GAN float32)
	miganPath := filepath.Join(dir, "migan.onnx")
	miganBytes := makePbModel(
		[][]byte{makePbValueInfo("input", onnxElemTypeFloat, []int64{1, 4, 512, 512})},
		[][]byte{makePbValueInfo("output", onnxElemTypeFloat, []int64{1, 3, 512, 512})},
	)
	_ = os.WriteFile(miganPath, miganBytes, 0o644)
	spec2, err := inspectONNXInpaintIO(miganPath)
	if err != nil {
		t.Fatalf("expected valid MI-GAN float32 ONNX, got %v", err)
	}
	if spec2.Schema != inpaintSchemaPacked4ChNCHW {
		t.Fatalf("expected packed 4ch NCHW, got %v", spec2.Schema)
	}

	// 3. Accept dual-NCHW uint8 model (MI-GAN, elemType = 2), including dynamic symbolic dims
	uint8Path := filepath.Join(dir, "uint8_migan.onnx")
	uint8Bytes := makePbModel(
		[][]byte{
			makePbValueInfo("image", onnxElemTypeUint8, []int64{1, 3, 512, 512}),
			makePbValueInfo("mask", onnxElemTypeUint8, []int64{1, 1, 512, 512}),
		},
		[][]byte{makePbValueInfo("result", onnxElemTypeUint8, []int64{1, 3, 512, 512})},
	)
	_ = os.WriteFile(uint8Path, uint8Bytes, 0o644)
	spec3, err := inspectONNXInpaintIO(uint8Path)
	if err != nil {
		t.Fatalf("expected valid uint8 dual-NCHW MI-GAN ONNX, got %v", err)
	}
	if spec3.Schema != inpaintSchemaDualNCHW ||
		spec3.ImageElemType != onnxElemTypeUint8 ||
		spec3.MaskElemType != onnxElemTypeUint8 ||
		spec3.OutputElemType != onnxElemTypeUint8 ||
		spec3.InputW != 512 || spec3.InputH != 512 {
		t.Fatalf("unexpected uint8 spec: %+v", spec3)
	}

	// Dynamic symbolic H/W uint8 MI-GAN (as exported by andraniksargsyan/migan)
	dynUint8Path := filepath.Join(dir, "uint8_migan_dyn.onnx")
	dynUint8Bytes := pbModel(func() []byte {
		var g []byte
		g = append(g, pbBytesField(11, pbValueInfo("image", onnxElemTypeUint8, []pbDim{{val: 1}, {val: 3}, {param: "H"}, {param: "W"}}))...)
		g = append(g, pbBytesField(11, pbValueInfo("mask", onnxElemTypeUint8, []pbDim{{val: 1}, {val: 1}, {param: "H"}, {param: "W"}}))...)
		g = append(g, pbBytesField(12, pbValueInfo("result", onnxElemTypeUint8, []pbDim{{val: 1}, {val: 3}, {param: "H"}, {param: "W"}}))...)
		return g
	}())
	_ = os.WriteFile(dynUint8Path, dynUint8Bytes, 0o644)
	specDyn, err := inspectONNXInpaintIO(dynUint8Path)
	if err != nil {
		t.Fatalf("expected valid dynamic uint8 MI-GAN ONNX, got %v", err)
	}
	if specDyn.InputW != 512 || specDyn.InputH != 512 || !specDyn.needsUint8Adapter() {
		t.Fatalf("unexpected dynamic uint8 spec: %+v", specDyn)
	}

	// 4. Reject FP16 dual-NCHW (elemType = 10) and uint8 packed 4-ch
	fp16Path := filepath.Join(dir, "fp16.onnx")
	fp16Bytes := makePbModel(
		[][]byte{
			makePbValueInfo("image", 10, []int64{1, 3, 512, 512}),
			makePbValueInfo("mask", 10, []int64{1, 1, 512, 512}),
		},
		[][]byte{makePbValueInfo("output", 10, []int64{1, 3, 512, 512})},
	)
	_ = os.WriteFile(fp16Path, fp16Bytes, 0o644)
	if _, err := inspectONNXInpaintIO(fp16Path); !errors.Is(err, ErrInvalidAIModel) {
		t.Fatalf("expected ErrInvalidAIModel for fp16 model, got %v", err)
	}

	uint8PackedPath := filepath.Join(dir, "uint8_packed.onnx")
	uint8PackedBytes := makePbModel(
		[][]byte{makePbValueInfo("input", onnxElemTypeUint8, []int64{1, 4, 512, 512})},
		[][]byte{makePbValueInfo("output", onnxElemTypeUint8, []int64{1, 3, 512, 512})},
	)
	_ = os.WriteFile(uint8PackedPath, uint8PackedBytes, 0o644)
	if _, err := inspectONNXInpaintIO(uint8PackedPath); !errors.Is(err, ErrInvalidAIModel) {
		t.Fatalf("expected ErrInvalidAIModel for uint8 packed 4-ch model, got %v", err)
	}
}

func TestFetchInpaintModel(t *testing.T) {
	validModel := makePbModel(
		[][]byte{
			makePbValueInfo("image", onnxElemTypeFloat, []int64{1, 3, 512, 512}),
			makePbValueInfo("mask", onnxElemTypeFloat, []int64{1, 1, 512, 512}),
		},
		[][]byte{makePbValueInfo("output", onnxElemTypeFloat, []int64{1, 3, 512, 512})},
	)
	sum := sha256.Sum256(validModel)
	sumHex := hex.EncodeToString(sum[:])

	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/valid.onnx":
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: int64(len(validModel)),
					Body:          io.NopCloser(bytes.NewReader(validModel)),
				}, nil
			case "/html":
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("<!doctype html><html>error</html>")),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("not-an-onnx-proto")),
				}, nil
			}
		}),
	}

	dir := t.TempDir()
	outPath, err := FetchInpaintModel(context.Background(), dir, InpaintPresetLaMa, ModelFetcherConfig{
		ModelURL:       "https://example.test/valid.onnx",
		ExpectedSHA256: sumHex,
		HTTPClient:     client,
	}, nil)
	if err != nil {
		t.Fatalf("expected FetchInpaintModel to succeed, got %v", err)
	}
	if filepath.Base(outPath) != "lama_fp32.onnx" {
		t.Fatalf("unexpected filename: %s", outPath)
	}

	// Reject HTML or invalid ONNX without committing file.
	badDir := t.TempDir()
	if _, err := FetchInpaintModel(context.Background(), badDir, InpaintPresetMIGAN, ModelFetcherConfig{
		ModelURL:   "https://example.test/bad.onnx",
		HTTPClient: client,
	}, nil); !errors.Is(err, ErrInvalidAIModel) {
		t.Fatalf("expected ErrInvalidAIModel for corrupt ONNX, got %v", err)
	}
	if entries, _ := os.ReadDir(badDir); len(entries) != 0 {
		t.Fatalf("expected no leaked temp files in %s, got %d", badDir, len(entries))
	}
}

func TestDecodeInpaintOutputHeuristics(t *testing.T) {
	spec := onnxInpaintIOSpec{OutputW: 2, OutputH: 2}
	// 1. [0..255] range detected before [-1..1] (CHW: 4 R, 4 G, 4 B)
	data255 := []float32{200, 200, 200, 200, 100, 100, 100, 100, 50, 50, 50, 50}
	out255 := decodeInpaintOutput(data255, spec)
	c := out255.NRGBAAt(0, 0)
	if c.R < 190 || c.G < 90 || c.B < 40 {
		t.Fatalf("expected [0..255] pixel near (200,100,50), got %+v", c)
	}

	// 2. [-1..1] range
	dataSigned := []float32{-1, -1, -1, -1, 0, 0, 0, 0, 1, 1, 1, 1}
	outSigned := decodeInpaintOutput(dataSigned, spec)
	cs := outSigned.NRGBAAt(0, 0)
	if cs.R != 0 || cs.G < 120 || cs.B != 255 {
		t.Fatalf("expected [-1..1] mapped to (0,128,255), got %+v", cs)
	}
}

func makePbNode(name, opType string, inputs, outputs []string) []byte {
	var node []byte
	for _, in := range inputs {
		node = append(node, pbBytesField(1, []byte(in))...)
	}
	for _, out := range outputs {
		node = append(node, pbBytesField(2, []byte(out))...)
	}
	if name != "" {
		node = append(node, pbBytesField(3, []byte(name))...)
	}
	node = append(node, pbBytesField(4, []byte(opType))...)
	return node
}

func makePbModelOpset(graph []byte, opsetVersion uint64) []byte {
	var m []byte
	m = append(m, pbVarintField(1, 7)...) // ir_version = 7
	m = append(m, pbBytesField(7, graph)...)
	opset := pbVarintField(2, opsetVersion) // OperatorSetIdProto.version
	m = append(m, pbBytesField(8, opset)...)
	return m
}

func TestWrapONNXInpaintUint8ToFloat32(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "migan.onnx")
	dstPath := filepath.Join(dir, "migan_wrapped.onnx")

	var graph []byte
	graph = append(graph, pbBytesField(1, makePbNode("id0", "Identity", []string{"image"}, []string{"result"}))...)
	graph = append(graph, pbBytesField(5, pbInitializer("weight0", 4096))...)
	graph = append(graph, pbBytesField(11, pbValueInfo("image", onnxElemTypeUint8, []pbDim{{val: 1}, {val: 3}, {param: "H"}, {param: "W"}}))...)
	graph = append(graph, pbBytesField(11, pbValueInfo("mask", onnxElemTypeUint8, []pbDim{{val: 1}, {val: 1}, {param: "H"}, {param: "W"}}))...)
	graph = append(graph, pbBytesField(12, pbValueInfo("result", onnxElemTypeUint8, []pbDim{{val: 1}, {val: 3}, {param: "H"}, {param: "W"}}))...)

	if err := os.WriteFile(srcPath, makePbModelOpset(graph, 13), 0o644); err != nil {
		t.Fatal(err)
	}
	origSpec, err := inspectONNXInpaintIO(srcPath)
	if err != nil {
		t.Fatalf("inspectONNXInpaintIO(src): %v", err)
	}

	wrappedSpec, err := wrapONNXInpaintUint8ToFloat32(srcPath, dstPath, origSpec)
	if err != nil {
		t.Fatalf("wrapONNXInpaintUint8ToFloat32: %v", err)
	}
	if wrappedSpec.ImageInputName == "image" || wrappedSpec.MaskInputName == "mask" || wrappedSpec.OutputName == "result" {
		t.Fatalf("expected synthetic float32 I/O names, got %+v", wrappedSpec)
	}

	reInspected, err := inspectONNXInpaintIO(dstPath)
	if err != nil {
		t.Fatalf("inspectONNXInpaintIO(dst): %v", err)
	}
	if reInspected.ImageElemType != onnxElemTypeFloat ||
		reInspected.MaskElemType != onnxElemTypeFloat ||
		reInspected.OutputElemType != onnxElemTypeFloat ||
		reInspected.InputW != 512 || reInspected.InputH != 512 {
		t.Fatalf("unexpected wrapped spec: %+v", reInspected)
	}
}

func TestFillAndDecodeInpaintUint8Contract(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	mask := []uint8{255, 0, 0, 255} // pixel 0 masked, pixel 1 unmasked

	// 1. uint8 MI-GAN: RGB in [0..255], mask 0=fill / 255=keep
	u8Spec := onnxInpaintIOSpec{
		Schema:         inpaintSchemaDualNCHW,
		ImageElemType:  onnxElemTypeUint8,
		MaskElemType:   onnxElemTypeUint8,
		OutputElemType: onnxElemTypeUint8,
		InputW:         2,
		InputH:         2,
		OutputW:        2,
		OutputH:        2,
	}
	inImg := make([]float32, 3*4)
	inMask := make([]float32, 4)
	fillInpaintInputs(img, mask, u8Spec, inImg, inMask)
	if inImg[0] != 200 || inImg[4] != 100 || inImg[8] != 50 {
		t.Fatalf("expected raw [0..255] RGB for uint8 model, got (%v,%v,%v)", inImg[0], inImg[4], inImg[8])
	}
	if inMask[0] != 0 || inMask[1] != 255 {
		t.Fatalf("expected MI-GAN mask polarity (0=fill, 255=keep), got (%v,%v)", inMask[0], inMask[1])
	}

	// Dark [0..1] float32 output from Cast(uint8->float32) must NOT be scaled by 255.
	darkOut := decodeInpaintOutput([]float32{1, 1, 1, 1, 0, 0, 0, 0, 1, 1, 1, 1}, u8Spec)
	if c := darkOut.NRGBAAt(0, 0); c.R != 1 || c.G != 0 || c.B != 1 {
		t.Fatalf("expected dark uint8 output (1,0,1), got %+v", c)
	}

	// 2. float32 LaMa: RGB in [0..1], mask 1=fill / 0=keep
	f32Spec := onnxInpaintIOSpec{
		Schema:         inpaintSchemaDualNCHW,
		ImageElemType:  onnxElemTypeFloat,
		MaskElemType:   onnxElemTypeFloat,
		OutputElemType: onnxElemTypeFloat,
		InputW:         2,
		InputH:         2,
	}
	fillInpaintInputs(img, mask, f32Spec, inImg, inMask)
	if inImg[0] > 1.0 || inMask[0] != 1.0 || inMask[1] != 0.0 {
		t.Fatalf("unexpected float32 LaMa inputs: r=%v mask=(%v,%v)", inImg[0], inMask[0], inMask[1])
	}
}

func TestFetchInpaintModelMIGANUint8(t *testing.T) {
	miganModel := makePbModel(
		[][]byte{
			makePbValueInfo("image", onnxElemTypeUint8, []int64{1, 3, 512, 512}),
			makePbValueInfo("mask", onnxElemTypeUint8, []int64{1, 1, 512, 512}),
		},
		[][]byte{makePbValueInfo("result", onnxElemTypeUint8, []int64{1, 3, 512, 512})},
	)
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: int64(len(miganModel)),
				Body:          io.NopCloser(bytes.NewReader(miganModel)),
			}, nil
		}),
	}
	dir := t.TempDir()
	outPath, err := FetchInpaintModel(context.Background(), dir, InpaintPresetMIGAN, ModelFetcherConfig{
		ModelURL:   "https://example.test/migan.onnx",
		HTTPClient: client,
	}, nil)
	if err != nil {
		t.Fatalf("expected FetchInpaintModel(MIGAN uint8) to succeed, got %v", err)
	}
	if filepath.Base(outPath) != "migan.onnx" {
		t.Fatalf("unexpected filename: %s", outPath)
	}
}

func TestInpaintAIUint8AdapterWithLocalORT(t *testing.T) {
	_, rtPath := ResolveInpaintModelComponentsIn("", "", "", "")
	if rtPath == "" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			for _, cand := range []string{
				filepath.Join(appData, "mtools", "tools", "models", "onnxruntime.dll"),
				filepath.Join(appData, "mtools", "tools", "onnxruntime.dll"),
			} {
				if isRegularNonEmptyFile(cand) {
					rtPath = cand
					break
				}
			}
		}
	}
	if rtPath == "" {
		t.Skip("local onnxruntime library not installed")
	}

	defer CloseAISession()

	dir := t.TempDir()
	modelPath := filepath.Join(dir, "migan_min.onnx")
	var graph []byte
	graph = append(graph, pbBytesField(1, makePbNode("and_mask", "BitwiseAnd", []string{"image", "mask"}, []string{"result"}))...)
	graph = append(graph, pbBytesField(2, []byte("migan_and_test"))...)
	graph = append(graph, pbBytesField(11, makePbValueInfo("image", onnxElemTypeUint8, []int64{1, 3, 16, 16}))...)
	graph = append(graph, pbBytesField(11, makePbValueInfo("mask", onnxElemTypeUint8, []int64{1, 1, 16, 16}))...)
	graph = append(graph, pbBytesField(12, makePbValueInfo("result", onnxElemTypeUint8, []int64{1, 3, 16, 16}))...)
	if err := os.WriteFile(modelPath, makePbModelOpset(graph, 18), 0o644); err != nil {
		t.Fatal(err)
	}

	src := makeInpaintTestImage(32, 32)
	mask := make([]uint8, 32*32)
	for y := 12; y < 20; y++ {
		for x := 12; x < 20; x++ {
			mask[y*32+x] = 255
		}
	}

	out, err := InpaintAI(context.Background(), src, mask, InpaintAISpec{
		ModelPath:   modelPath,
		RuntimePath: rtPath,
	})
	if err != nil {
		t.Fatalf("InpaintAI(uint8 adapter): %v", err)
	}

	// Unmasked corner must stay bit-exact; masked center becomes dark (Min(image, 0) == 0).
	if got, want := out.NRGBAAt(2, 2), src.NRGBAAt(2, 2); got != want {
		t.Fatalf("unmasked pixel modified: got %+v want %+v", got, want)
	}
	if c := out.NRGBAAt(16, 16); c.R > 20 || c.G > 20 || c.B > 20 {
		t.Fatalf("expected masked center to reflect uint8 Min(image,0)=0, got %+v", c)
	}

	CloseAISession()
	leftover, _ := filepath.Glob(filepath.Join(os.TempDir(), "mtools-inpaint-f32-*.onnx"))
	if len(leftover) > 0 {
		t.Fatalf("expected temp adapted ONNX files cleaned up, found %v", leftover)
	}
}
