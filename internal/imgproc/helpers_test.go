package imgproc

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func makeTestNRGBA(w, h int, col color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, col)
		}
	}
	return img
}

func makeEditorTestImage(w, h int) *image.NRGBA {
	return makeTestNRGBA(w, h, color.NRGBA{R: 200, G: 210, B: 220, A: 255})
}

func makeTestPNGBytes(t *testing.T, w, h int, col color.NRGBA) []byte {
	t.Helper()
	img := makeTestNRGBA(w, h, col)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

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

func pbAppendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func pbTag(fieldNum uint64, wireType uint64) []byte {
	return pbAppendVarint(nil, (fieldNum<<3)|wireType)
}

func pbBytesField(fieldNum uint64, payload []byte) []byte {
	var out []byte
	out = append(out, pbTag(fieldNum, 2)...)
	out = pbAppendVarint(out, uint64(len(payload)))
	out = append(out, payload...)
	return out
}

func pbVarintField(fieldNum uint64, v uint64) []byte {
	var out []byte
	out = append(out, pbTag(fieldNum, 0)...)
	return pbAppendVarint(out, v)
}

type pbDim struct {
	val   int64
	param string
	empty bool
}

func pbValueInfo(name string, elemType int32, dims []pbDim) []byte {
	var shape []byte
	for _, d := range dims {
		var dimMsg []byte
		if !d.empty {
			if d.param != "" {
				dimMsg = append(dimMsg, pbBytesField(2, []byte(d.param))...)
			} else if d.val > 0 {
				dimMsg = append(dimMsg, pbVarintField(1, uint64(d.val))...)
			}
		}
		shape = append(shape, pbBytesField(1, dimMsg)...)
	}
	var tensorType []byte
	if elemType != 0 {
		tensorType = append(tensorType, pbVarintField(1, uint64(elemType))...)
	}
	if len(dims) > 0 {
		tensorType = append(tensorType, pbBytesField(2, shape)...)
	}
	typeProto := pbBytesField(1, tensorType)
	var vi []byte
	vi = append(vi, pbBytesField(1, []byte(name))...)
	vi = append(vi, pbBytesField(2, typeProto)...)
	return vi
}

func pbInitializer(name string, rawSize int) []byte {
	var tp []byte
	if rawSize > 0 {
		tp = append(tp, pbBytesField(9, make([]byte, rawSize))...) // TensorProto.raw_data before name
	}
	tp = append(tp, pbBytesField(8, []byte(name))...) // TensorProto.name
	return tp
}

func pbModel(graph []byte) []byte {
	var m []byte
	m = append(m, pbVarintField(1, 7)...) // ir_version = 7
	m = append(m, pbBytesField(7, graph)...)
	return m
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
