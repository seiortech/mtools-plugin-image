package imgproc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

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

func TestInspectONNXModelIO(t *testing.T) {
	t.Run("rembg u2netp with legacy initializer in graph.input and large raw_data", func(t *testing.T) {
		var g []byte
		// Legacy opset <= 11: initializer also appears in graph.input BEFORE graph.initializer.
		g = append(g, pbBytesField(11, pbValueInfo("conv1.weight", onnxElemTypeFloat, []pbDim{{val: 64}, {val: 3}, {val: 3}, {val: 3}}))...)
		g = append(g, pbBytesField(11, pbValueInfo("input.1", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 3}, {val: 320}, {val: 320}}))...)
		g = append(g, pbBytesField(5, pbInitializer("conv1.weight", 64*1024))...)
		g = append(g, pbBytesField(12, pbValueInfo("1959", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 1}, {val: 320}, {val: 320}}))...)
		for _, side := range []string{"1960", "1961", "1962", "1963", "1964", "1965"} {
			g = append(g, pbBytesField(12, pbValueInfo(side, onnxElemTypeFloat, []pbDim{{param: "d0"}, {param: "d1"}, {param: "d2"}, {param: "d3"}}))...)
		}
		model := pbModel(g)

		p := filepath.Join(t.TempDir(), "u2netp.onnx")
		if err := os.WriteFile(p, model, 0o644); err != nil {
			t.Fatal(err)
		}
		spec, err := inspectONNXModelIO(p)
		if err != nil {
			t.Fatalf("inspectONNXModelIO failed: %v", err)
		}
		if spec.InputName != "input.1" || spec.OutputName != "1959" ||
			spec.InputW != 320 || spec.InputH != 320 ||
			spec.OutputW != 320 || spec.OutputH != 320 || spec.OutputRank != 4 {
			t.Fatalf("unexpected spec: %+v", spec)
		}
	})

	t.Run("d0 exported u2net", func(t *testing.T) {
		var g []byte
		g = append(g, pbBytesField(11, pbValueInfo("input.1", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 3}, {val: 320}, {val: 320}}))...)
		g = append(g, pbBytesField(12, pbValueInfo("d0", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 1}, {val: 320}, {val: 320}}))...)
		spec, err := parseONNXModelIO(bytes.NewReader(pbModel(g)), int64(len(pbModel(g))))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if spec.InputName != "input.1" || spec.OutputName != "d0" {
			t.Fatalf("unexpected names: %+v", spec)
		}
	})

	t.Run("custom 1024x1024 model", func(t *testing.T) {
		var g []byte
		g = append(g, pbBytesField(11, pbValueInfo("input_image", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 3}, {val: 1024}, {val: 1024}}))...)
		g = append(g, pbBytesField(12, pbValueInfo("output_image", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 1}, {val: 1024}, {val: 1024}}))...)
		m := pbModel(g)
		spec, err := parseONNXModelIO(bytes.NewReader(m), int64(len(m)))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if spec.InputName != "input_image" || spec.OutputName != "output_image" ||
			spec.InputW != 1024 || spec.InputH != 1024 || spec.OutputW != 1024 || spec.OutputH != 1024 {
			t.Fatalf("unexpected 1024 spec: %+v", spec)
		}
	})

	t.Run("dynamic symbolic dims default to 320", func(t *testing.T) {
		var g []byte
		g = append(g, pbBytesField(11, pbValueInfo("input", onnxElemTypeFloat, []pbDim{{param: "batch"}, {val: 3}, {param: "h"}, {param: "w"}}))...)
		g = append(g, pbBytesField(12, pbValueInfo("output", onnxElemTypeFloat, []pbDim{{param: "batch"}, {val: 1}, {empty: true}, {empty: true}}))...)
		m := pbModel(g)
		spec, err := parseONNXModelIO(bytes.NewReader(m), int64(len(m)))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if spec.InputW != 320 || spec.InputH != 320 || spec.OutputW != 320 || spec.OutputH != 320 || spec.OutputRank != 4 {
			t.Fatalf("unexpected dynamic spec: %+v", spec)
		}
	})

	t.Run("rank-3 output", func(t *testing.T) {
		var g []byte
		g = append(g, pbBytesField(11, pbValueInfo("input", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 3}, {val: 320}, {val: 320}}))...)
		g = append(g, pbBytesField(12, pbValueInfo("mask", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 320}, {val: 320}}))...)
		m := pbModel(g)
		spec, err := parseONNXModelIO(bytes.NewReader(m), int64(len(m)))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if spec.OutputName != "mask" || spec.OutputRank != 3 || spec.OutputW != 320 || spec.OutputH != 320 {
			t.Fatalf("unexpected rank-3 spec: %+v", spec)
		}
	})

	t.Run("rejections return ErrInvalidAIModel", func(t *testing.T) {
		var fp16Graph []byte
		fp16Graph = append(fp16Graph, pbBytesField(11, pbValueInfo("input", 10, []pbDim{{val: 1}, {val: 3}, {val: 320}, {val: 320}}))...)
		fp16Graph = append(fp16Graph, pbBytesField(12, pbValueInfo("out", 10, []pbDim{{val: 1}, {val: 1}, {val: 320}, {val: 320}}))...)

		var badChannelsGraph []byte
		badChannelsGraph = append(badChannelsGraph, pbBytesField(11, pbValueInfo("input", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 1}, {val: 320}, {val: 320}}))...)
		badChannelsGraph = append(badChannelsGraph, pbBytesField(12, pbValueInfo("out", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 1}, {val: 320}, {val: 320}}))...)

		var noOutputsGraph []byte
		noOutputsGraph = append(noOutputsGraph, pbBytesField(11, pbValueInfo("input", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 3}, {val: 320}, {val: 320}}))...)

		cases := []struct {
			name string
			data []byte
		}{
			{"empty", []byte{}},
			{"html", []byte("<html>404</html>")},
			{"random_garbage", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x05}},
			{"unsupported_wire_type", []byte{0x0b}}, // field 1, wire type 3
			{"missing_graph", pbVarintField(1, 7)},
			{"no_outputs", pbModel(noOutputsGraph)},
			{"fp16", pbModel(fp16Graph)},
			{"wrong_input_channels", pbModel(badChannelsGraph)},
		}

		for _, tc := range cases {
			_, err := parseONNXModelIO(bytes.NewReader(tc.data), int64(len(tc.data)))
			if !errors.Is(err, ErrInvalidAIModel) {
				t.Errorf("%s: expected ErrInvalidAIModel, got %v", tc.name, err)
			}
		}
	})
}

// Keep binary import used if needed.
var _ = binary.LittleEndian

func TestONNXMetaSplitGraphAndInpaintSelection(t *testing.T) {
	// Split GraphProto fields merged across top-level chunks
	partA := pbBytesField(11, pbValueInfo("image", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 3}, {val: 512}, {val: 512}}))
	partB := pbBytesField(11, pbValueInfo("mask", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 1}, {val: 512}, {val: 512}}))
	partC := pbBytesField(12, pbValueInfo("output", onnxElemTypeFloat, []pbDim{{val: 1}, {val: 3}, {val: 512}, {val: 512}}))
	model := append(pbVarintField(1, 7), pbBytesField(7, partA)...)
	model = append(model, pbBytesField(7, partB)...)
	model = append(model, pbBytesField(7, partC)...)

	rawInputs, outputs, initializers, err := parseONNXGraphMeta(bytes.NewReader(model), int64(len(model)))
	if err != nil {
		t.Fatalf("parseONNXGraphMeta split graph: %v", err)
	}
	spec, err := selectInpaintIO(rawInputs, outputs, initializers)
	if err != nil {
		t.Fatalf("selectInpaintIO split graph: %v", err)
	}
	if spec.ImageInputName != "image" || spec.MaskInputName != "mask" || spec.OutputName != "output" {
		t.Fatalf("selectInpaintIO = (%q,%q,%q)", spec.ImageInputName, spec.MaskInputName, spec.OutputName)
	}
}
