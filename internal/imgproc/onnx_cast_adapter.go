package imgproc

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type onnxProtoSpan struct {
	off    int64
	length int64
}

type onnxGraphIOEntry struct {
	span       onnxProtoSpan
	name       string
	shapeBytes []byte
}

func onnxPBAppendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func onnxPBTag(fieldNum uint64, wireType uint64) []byte {
	return onnxPBAppendVarint(nil, (fieldNum<<3)|wireType)
}

func onnxPBBytesField(fieldNum uint64, payload []byte) []byte {
	out := make([]byte, 0, len(payload)+16)
	out = append(out, onnxPBTag(fieldNum, 2)...)
	out = onnxPBAppendVarint(out, uint64(len(payload)))
	out = append(out, payload...)
	return out
}

func onnxPBVarintField(fieldNum uint64, v uint64) []byte {
	out := make([]byte, 0, 16)
	out = append(out, onnxPBTag(fieldNum, 0)...)
	return onnxPBAppendVarint(out, v)
}

func extractValueInfoNameAndShape(data []byte) (string, []byte, error) {
	var name string
	var shapeBytes []byte
	pos := 0
	for pos < len(data) {
		tag, next, err := sliceReadVarint(data, pos)
		if err != nil {
			return "", nil, err
		}
		pos = next
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return "", nil, fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		switch {
		case fieldNum == 1 && wireType == 2:
			ln, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return "", nil, err
			}
			pos = next
			if ln > uint64(maxONNXNameBytes) || ln > uint64(len(data)-pos) {
				return "", nil, fmt.Errorf("%w: invalid tensor name length", ErrInvalidAIModel)
			}
			name = string(data[pos : pos+int(ln)])
			pos += int(ln)
		case fieldNum == 2 && wireType == 2:
			ln, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return "", nil, err
			}
			pos = next
			if ln > uint64(len(data)-pos) {
				return "", nil, fmt.Errorf("%w: truncated type proto", ErrInvalidAIModel)
			}
			sb, err := extractTypeProtoShape(data[pos : pos+int(ln)])
			if err != nil {
				return "", nil, err
			}
			shapeBytes = sb
			pos += int(ln)
		default:
			pos, err = sliceSkipField(data, pos, wireType)
			if err != nil {
				return "", nil, err
			}
		}
	}
	return name, shapeBytes, nil
}

func extractTypeProtoShape(data []byte) ([]byte, error) {
	pos := 0
	for pos < len(data) {
		tag, next, err := sliceReadVarint(data, pos)
		if err != nil {
			return nil, err
		}
		pos = next
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return nil, fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		if fieldNum == 1 && wireType == 2 { // TypeProto.tensor_type
			ln, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return nil, err
			}
			pos = next
			if ln > uint64(len(data)-pos) {
				return nil, fmt.Errorf("%w: truncated tensor type", ErrInvalidAIModel)
			}
			return extractTensorTypeShape(data[pos : pos+int(ln)])
		}
		pos, err = sliceSkipField(data, pos, wireType)
		if err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func extractTensorTypeShape(data []byte) ([]byte, error) {
	pos := 0
	for pos < len(data) {
		tag, next, err := sliceReadVarint(data, pos)
		if err != nil {
			return nil, err
		}
		pos = next
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return nil, fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		if fieldNum == 2 && wireType == 2 { // Tensor.shape
			ln, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return nil, err
			}
			pos = next
			if ln > uint64(len(data)-pos) {
				return nil, fmt.Errorf("%w: truncated tensor shape", ErrInvalidAIModel)
			}
			out := make([]byte, int(ln))
			copy(out, data[pos:pos+int(ln)])
			return out, nil
		}
		pos, err = sliceSkipField(data, pos, wireType)
		if err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func buildFloat32ValueInfoField(fieldNum uint64, name string, shapeBytes []byte) []byte {
	tensorType := onnxPBVarintField(1, uint64(onnxElemTypeFloat))
	if len(shapeBytes) > 0 {
		tensorType = append(tensorType, onnxPBBytesField(2, shapeBytes)...)
	}
	typeProto := onnxPBBytesField(1, tensorType)
	vi := make([]byte, 0, len(name)+len(typeProto)+16)
	vi = append(vi, onnxPBBytesField(1, []byte(name))...)
	vi = append(vi, onnxPBBytesField(2, typeProto)...)
	return onnxPBBytesField(fieldNum, vi)
}

func buildCastNodeField(nodeName, inputName, outputName string, toElemType int64) []byte {
	const onnxAttrTypeInt uint64 = 2 // AttributeProto.INT
	attr := make([]byte, 0, 32)
	attr = append(attr, onnxPBBytesField(1, []byte("to"))...)
	attr = append(attr, onnxPBVarintField(3, uint64(toElemType))...)
	attr = append(attr, onnxPBVarintField(20, onnxAttrTypeInt)...)

	node := make([]byte, 0, len(nodeName)+len(inputName)+len(outputName)+len(attr)+32)
	node = append(node, onnxPBBytesField(1, []byte(inputName))...)
	node = append(node, onnxPBBytesField(2, []byte(outputName))...)
	node = append(node, onnxPBBytesField(3, []byte(nodeName))...)
	node = append(node, onnxPBBytesField(4, []byte("Cast"))...)
	node = append(node, onnxPBBytesField(5, attr)...)
	return onnxPBBytesField(1, node)
}

func uniqueSyntheticTensorName(base string, used map[string]struct{}) string {
	cand := base
	for i := 2; ; i++ {
		if _, exists := used[cand]; !exists {
			used[cand] = struct{}{}
			return cand
		}
		cand = fmt.Sprintf("%s_%d", base, i)
	}
}

// wrapONNXInpaintUint8ToFloat32 streams srcPath into dstPath while prepending
// float32->uint8 Cast nodes for uint8 graph inputs and appending a uint8->float32
// Cast node for a uint8 graph output. Initializer weight tensors are copied as raw
// file spans without loading them into memory.
func wrapONNXInpaintUint8ToFloat32(srcPath, dstPath string, spec onnxInpaintIOSpec) (onnxInpaintIOSpec, error) {
	if !spec.needsUint8Adapter() {
		return spec, nil
	}

	srcFile, err := os.Open(srcPath)
	if err != nil {
		return onnxInpaintIOSpec{}, err
	}
	defer srcFile.Close()

	st, err := srcFile.Stat()
	if err != nil {
		return onnxInpaintIOSpec{}, err
	}
	size := st.Size()
	if !st.Mode().IsRegular() || size <= 0 || size > maxONNXModelBytes {
		return onnxInpaintIOSpec{}, fmt.Errorf("%w: invalid model file size", ErrInvalidAIModel)
	}

	r := newProtoReader(srcFile, size)
	var preGraphFields, postGraphFields []onnxProtoSpan
	var nodeFields, otherGraphFields []onnxProtoSpan
	var inputEntries, outputEntries []onnxGraphIOEntry
	foundGraph := false

	const maxONNXIOEntries = 256
	for r.pos < size {
		fieldStart := r.pos
		tag, err := r.readVarint(size)
		if err != nil {
			return onnxInpaintIOSpec{}, err
		}
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return onnxInpaintIOSpec{}, fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		if fieldNum == 7 && wireType == 2 {
			ln, err := r.readVarint(size)
			if err != nil {
				return onnxInpaintIOSpec{}, err
			}
			if ln > uint64(size-r.pos) {
				return onnxInpaintIOSpec{}, fmt.Errorf("%w: truncated graph", ErrInvalidAIModel)
			}
			limit := r.pos + int64(ln)
			for r.pos < limit {
				gStart := r.pos
				gTag, err := r.readVarint(limit)
				if err != nil {
					return onnxInpaintIOSpec{}, err
				}
				gFieldNum := gTag >> 3
				gWireType := gTag & 7
				if gFieldNum == 0 {
					return onnxInpaintIOSpec{}, fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
				}
				switch {
				case gFieldNum == 1 && gWireType == 2: // GraphProto.node
					if err := r.skipField(gWireType, limit); err != nil {
						return onnxInpaintIOSpec{}, err
					}
					nodeFields = append(nodeFields, onnxProtoSpan{off: gStart, length: r.pos - gStart})
				case gFieldNum == 11 && gWireType == 2: // GraphProto.input
					if len(inputEntries) >= maxONNXIOEntries {
						return onnxInpaintIOSpec{}, fmt.Errorf("%w: too many graph inputs", ErrInvalidAIModel)
					}
					viLen, err := r.readVarint(limit)
					if err != nil {
						return onnxInpaintIOSpec{}, err
					}
					raw, err := r.readBytes(int64(viLen), maxONNXValueInfoBytes, limit)
					if err != nil {
						return onnxInpaintIOSpec{}, err
					}
					name, shapeBytes, err := extractValueInfoNameAndShape(raw)
					if err != nil {
						return onnxInpaintIOSpec{}, err
					}
					inputEntries = append(inputEntries, onnxGraphIOEntry{
						span:       onnxProtoSpan{off: gStart, length: r.pos - gStart},
						name:       name,
						shapeBytes: shapeBytes,
					})
				case gFieldNum == 12 && gWireType == 2: // GraphProto.output
					if len(outputEntries) >= maxONNXIOEntries {
						return onnxInpaintIOSpec{}, fmt.Errorf("%w: too many graph outputs", ErrInvalidAIModel)
					}
					viLen, err := r.readVarint(limit)
					if err != nil {
						return onnxInpaintIOSpec{}, err
					}
					raw, err := r.readBytes(int64(viLen), maxONNXValueInfoBytes, limit)
					if err != nil {
						return onnxInpaintIOSpec{}, err
					}
					name, shapeBytes, err := extractValueInfoNameAndShape(raw)
					if err != nil {
						return onnxInpaintIOSpec{}, err
					}
					outputEntries = append(outputEntries, onnxGraphIOEntry{
						span:       onnxProtoSpan{off: gStart, length: r.pos - gStart},
						name:       name,
						shapeBytes: shapeBytes,
					})
				default:
					if err := r.skipField(gWireType, limit); err != nil {
						return onnxInpaintIOSpec{}, err
					}
					otherGraphFields = append(otherGraphFields, onnxProtoSpan{off: gStart, length: r.pos - gStart})
				}
			}
			foundGraph = true
			continue
		}

		if err := r.skipField(wireType, size); err != nil {
			return onnxInpaintIOSpec{}, err
		}
		sp := onnxProtoSpan{off: fieldStart, length: r.pos - fieldStart}
		if !foundGraph {
			preGraphFields = append(preGraphFields, sp)
		} else {
			postGraphFields = append(postGraphFields, sp)
		}
	}
	if !foundGraph {
		return onnxInpaintIOSpec{}, fmt.Errorf("%w: missing ONNX graph", ErrInvalidAIModel)
	}

	usedNames := make(map[string]struct{}, len(inputEntries)+len(outputEntries)+3)
	for _, in := range inputEntries {
		if in.name != "" {
			usedNames[in.name] = struct{}{}
		}
	}
	for _, out := range outputEntries {
		if out.name != "" {
			usedNames[out.name] = struct{}{}
		}
	}

	adaptedSpec := spec
	var prependedNodes [][]byte
	var appendedNodes [][]byte

	if spec.ImageElemType == onnxElemTypeUint8 {
		newImgName := uniqueSyntheticTensorName("__mtools_f32_image", usedNames)
		prependedNodes = append(prependedNodes, buildCastNodeField("__mtools_cast_in_image", newImgName, spec.ImageInputName, int64(onnxElemTypeUint8)))
		adaptedSpec.ImageInputName = newImgName
	}
	if spec.MaskElemType == onnxElemTypeUint8 {
		newMaskName := uniqueSyntheticTensorName("__mtools_f32_mask", usedNames)
		prependedNodes = append(prependedNodes, buildCastNodeField("__mtools_cast_in_mask", newMaskName, spec.MaskInputName, int64(onnxElemTypeUint8)))
		adaptedSpec.MaskInputName = newMaskName
	}
	if spec.OutputElemType == onnxElemTypeUint8 {
		newOutName := uniqueSyntheticTensorName("__mtools_f32_output", usedNames)
		appendedNodes = append(appendedNodes, buildCastNodeField("__mtools_cast_out", spec.OutputName, newOutName, int64(onnxElemTypeFloat)))
		adaptedSpec.OutputName = newOutName
	}

	type rewrittenField struct {
		bytes []byte
		span  onnxProtoSpan
	}
	rewrittenInputs := make([]rewrittenField, 0, len(inputEntries))
	for _, in := range inputEntries {
		switch {
		case spec.ImageElemType == onnxElemTypeUint8 && in.name == spec.ImageInputName:
			rewrittenInputs = append(rewrittenInputs, rewrittenField{bytes: buildFloat32ValueInfoField(11, adaptedSpec.ImageInputName, in.shapeBytes)})
		case spec.MaskElemType == onnxElemTypeUint8 && in.name == spec.MaskInputName:
			rewrittenInputs = append(rewrittenInputs, rewrittenField{bytes: buildFloat32ValueInfoField(11, adaptedSpec.MaskInputName, in.shapeBytes)})
		default:
			rewrittenInputs = append(rewrittenInputs, rewrittenField{span: in.span})
		}
	}
	rewrittenOutputs := make([]rewrittenField, 0, len(outputEntries))
	for _, out := range outputEntries {
		if spec.OutputElemType == onnxElemTypeUint8 && out.name == spec.OutputName {
			rewrittenOutputs = append(rewrittenOutputs, rewrittenField{bytes: buildFloat32ValueInfoField(12, adaptedSpec.OutputName, out.shapeBytes)})
		} else {
			rewrittenOutputs = append(rewrittenOutputs, rewrittenField{span: out.span})
		}
	}

	var newGraphLen int64
	for _, b := range prependedNodes {
		newGraphLen += int64(len(b))
	}
	for _, sp := range nodeFields {
		newGraphLen += sp.length
	}
	for _, b := range appendedNodes {
		newGraphLen += int64(len(b))
	}
	for _, sp := range otherGraphFields {
		newGraphLen += sp.length
	}
	for _, rf := range rewrittenInputs {
		if len(rf.bytes) > 0 {
			newGraphLen += int64(len(rf.bytes))
		} else {
			newGraphLen += rf.span.length
		}
	}
	for _, rf := range rewrittenOutputs {
		if len(rf.bytes) > 0 {
			newGraphLen += int64(len(rf.bytes))
		} else {
			newGraphLen += rf.span.length
		}
	}

	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".mtools-onnx-wrap-*.tmp")
	if err != nil {
		return onnxInpaintIOSpec{}, err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		_ = tmp.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriterSize(tmp, 64*1024)
	copySpan := func(sp onnxProtoSpan) error {
		if sp.length <= 0 {
			return nil
		}
		_, err := io.CopyN(bw, io.NewSectionReader(srcFile, sp.off, sp.length), sp.length)
		return err
	}

	for _, sp := range preGraphFields {
		if err := copySpan(sp); err != nil {
			return onnxInpaintIOSpec{}, err
		}
	}
	if _, err := bw.Write(onnxPBTag(7, 2)); err != nil {
		return onnxInpaintIOSpec{}, err
	}
	if _, err := bw.Write(onnxPBAppendVarint(nil, uint64(newGraphLen))); err != nil {
		return onnxInpaintIOSpec{}, err
	}
	for _, b := range prependedNodes {
		if _, err := bw.Write(b); err != nil {
			return onnxInpaintIOSpec{}, err
		}
	}
	for _, sp := range nodeFields {
		if err := copySpan(sp); err != nil {
			return onnxInpaintIOSpec{}, err
		}
	}
	for _, b := range appendedNodes {
		if _, err := bw.Write(b); err != nil {
			return onnxInpaintIOSpec{}, err
		}
	}
	for _, sp := range otherGraphFields {
		if err := copySpan(sp); err != nil {
			return onnxInpaintIOSpec{}, err
		}
	}
	for _, rf := range rewrittenInputs {
		if len(rf.bytes) > 0 {
			if _, err := bw.Write(rf.bytes); err != nil {
				return onnxInpaintIOSpec{}, err
			}
		} else if err := copySpan(rf.span); err != nil {
			return onnxInpaintIOSpec{}, err
		}
	}
	for _, rf := range rewrittenOutputs {
		if len(rf.bytes) > 0 {
			if _, err := bw.Write(rf.bytes); err != nil {
				return onnxInpaintIOSpec{}, err
			}
		} else if err := copySpan(rf.span); err != nil {
			return onnxInpaintIOSpec{}, err
		}
	}
	for _, sp := range postGraphFields {
		if err := copySpan(sp); err != nil {
			return onnxInpaintIOSpec{}, err
		}
	}

	if err := bw.Flush(); err != nil {
		return onnxInpaintIOSpec{}, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return onnxInpaintIOSpec{}, err
	}
	if err := tmp.Sync(); err != nil {
		return onnxInpaintIOSpec{}, err
	}
	if err := tmp.Close(); err != nil {
		return onnxInpaintIOSpec{}, err
	}
	if err := replaceFileAtomic(tmpPath, dstPath); err != nil {
		return onnxInpaintIOSpec{}, err
	}
	cleanupTmp = false
	return adaptedSpec, nil
}
