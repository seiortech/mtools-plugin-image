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
	var shape []byte
	for _, d := range dims {
		dimMsg := pbVarintField(1, uint64(d))
		shape = append(shape, pbBytesField(1, dimMsg)...)
	}
	tensorType := append(pbVarintField(1, uint64(elemType)), pbBytesField(2, shape)...)
	typeProto := pbBytesField(1, tensorType)
	var out []byte
	out = append(out, pbBytesField(1, []byte(name))...)
	out = append(out, pbBytesField(2, typeProto)...)
	return out
}

func makePbModel(inputs, outputs [][]byte) []byte {
	var graph []byte
	for _, in := range inputs {
		graph = append(graph, pbBytesField(11, in)...)
	}
	for _, out := range outputs {
		graph = append(graph, pbBytesField(12, out)...)
	}
	return pbBytesField(7, graph)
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

	// 3. Reject uint8 model (elemType = 2)
	uint8Path := filepath.Join(dir, "uint8.onnx")
	uint8Bytes := makePbModel(
		[][]byte{
			makePbValueInfo("image", 2, []int64{1, 3, 512, 512}),
			makePbValueInfo("mask", 2, []int64{1, 1, 512, 512}),
		},
		[][]byte{makePbValueInfo("output", 2, []int64{1, 3, 512, 512})},
	)
	_ = os.WriteFile(uint8Path, uint8Bytes, 0o644)
	if _, err := inspectONNXInpaintIO(uint8Path); !errors.Is(err, ErrInvalidAIModel) {
		t.Fatalf("expected ErrInvalidAIModel for uint8 model, got %v", err)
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
