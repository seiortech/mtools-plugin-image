package imgproc

import (
	"fmt"
	"io"
	"os"
)

const (
	maxONNXModelBytes     int64 = 1 << 30 // 1 GiB
	maxONNXValueInfoBytes int64 = 1 << 20 // 1 MiB
	maxONNXNameBytes      int64 = 4096
	minAISide             int64 = 16
	maxAISide             int64 = 4096
	onnxElemTypeFloat     int32 = 1
	onnxElemTypeUint8     int32 = 2
)

type onnxTensorMeta struct {
	Name     string
	ElemType int32
	Dims     []int64 // >0 concrete, 0 dynamic/symbolic
}

type onnxModelIOSpec struct {
	InputName  string
	OutputName string
	InputW     int
	InputH     int
	OutputW    int
	OutputH    int
	OutputRank int // 4 ([1,1,H,W]) or 3 ([1,H,W])
}

type onnxInpaintSchema uint8

const (
	inpaintSchemaDualNCHW      onnxInpaintSchema = iota + 1 // image [1,3,H,W] + mask [1,1,H,W] -> [1,3,H,W]
	inpaintSchemaPacked4ChNCHW                              // [1,4,H,W] -> [1,3,H,W]
	inpaintSchemaPacked4ChNHWC                              // [1,H,W,4] -> [1,H,W,3]
)

type onnxInpaintIOSpec struct {
	Schema         onnxInpaintSchema
	ImageInputName string
	MaskInputName  string
	OutputName     string
	ImageElemType  int32
	MaskElemType   int32
	OutputElemType int32
	InputW         int
	InputH         int
	OutputW        int
	OutputH        int
}

func (s onnxInpaintIOSpec) needsUint8Adapter() bool {
	return s.ImageElemType == onnxElemTypeUint8 ||
		s.MaskElemType == onnxElemTypeUint8 ||
		s.OutputElemType == onnxElemTypeUint8
}

func elemTypeOrFloat(t int32) int32 {
	if t == 0 {
		return onnxElemTypeFloat
	}
	return t
}

type protoReader struct {
	rs   io.ReadSeeker
	buf  [4096]byte
	off  int
	end  int
	pos  int64
	size int64
}

func newProtoReader(rs io.ReadSeeker, size int64) *protoReader {
	return &protoReader{rs: rs, size: size}
}

func (p *protoReader) readByte(limit int64) (byte, error) {
	if p.pos >= limit {
		return 0, fmt.Errorf("%w: unexpected EOF", ErrInvalidAIModel)
	}
	if p.off >= p.end {
		n, err := p.rs.Read(p.buf[:])
		if n == 0 {
			if err != nil && err != io.EOF {
				return 0, fmt.Errorf("%w: %v", ErrInvalidAIModel, err)
			}
			return 0, fmt.Errorf("%w: unexpected EOF", ErrInvalidAIModel)
		}
		p.off = 0
		p.end = n
	}
	b := p.buf[p.off]
	p.off++
	p.pos++
	return b, nil
}

func (p *protoReader) readVarint(limit int64) (uint64, error) {
	var val uint64
	for i := 0; i < 10; i++ {
		b, err := p.readByte(limit)
		if err != nil {
			return 0, err
		}
		if i == 9 && b > 1 {
			return 0, fmt.Errorf("%w: varint overflow", ErrInvalidAIModel)
		}
		val |= uint64(b&0x7f) << (7 * i)
		if b < 0x80 {
			return val, nil
		}
	}
	return 0, fmt.Errorf("%w: varint too long", ErrInvalidAIModel)
}

func (p *protoReader) skip(n, limit int64) error {
	if n < 0 || n > limit-p.pos {
		return fmt.Errorf("%w: truncated field", ErrInvalidAIModel)
	}
	if n == 0 {
		return nil
	}
	avail := int64(p.end - p.off)
	if n <= avail {
		p.off += int(n)
		p.pos += n
		return nil
	}
	target := p.pos + n
	if _, err := p.rs.Seek(target, io.SeekStart); err != nil {
		return fmt.Errorf("%w: seek: %v", ErrInvalidAIModel, err)
	}
	p.off = 0
	p.end = 0
	p.pos = target
	return nil
}

func (p *protoReader) readBytes(n, maxAllowed, limit int64) ([]byte, error) {
	if n < 0 || n > maxAllowed || n > limit-p.pos {
		return nil, fmt.Errorf("%w: invalid field length", ErrInvalidAIModel)
	}
	if n == 0 {
		return nil, nil
	}
	out := make([]byte, int(n))
	copied := 0
	if p.off < p.end {
		take := min(p.end-p.off, int(n))
		copy(out, p.buf[p.off:p.off+take])
		p.off += take
		copied += take
	}
	if copied < int(n) {
		if _, err := io.ReadFull(p.rs, out[copied:]); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidAIModel, err)
		}
	}
	p.pos += n
	return out, nil
}

func (p *protoReader) skipField(wireType uint64, limit int64) error {
	switch wireType {
	case 0:
		_, err := p.readVarint(limit)
		return err
	case 1:
		return p.skip(8, limit)
	case 2:
		ln, err := p.readVarint(limit)
		if err != nil {
			return err
		}
		if ln > uint64(limit-p.pos) {
			return fmt.Errorf("%w: truncated length-delimited field", ErrInvalidAIModel)
		}
		return p.skip(int64(ln), limit)
	case 5:
		return p.skip(4, limit)
	default:
		return fmt.Errorf("%w: unsupported protobuf wire type %d", ErrInvalidAIModel, wireType)
	}
}

// inspectONNXModelIO reads the ONNX ModelProto graph input/output metadata
// using bounded streaming I/O so large weight tensors are skipped without
// loading them into memory.
func inspectONNXModelIO(modelPath string) (onnxModelIOSpec, error) {
	f, err := os.Open(modelPath)
	if err != nil {
		return onnxModelIOSpec{}, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return onnxModelIOSpec{}, err
	}
	if !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxONNXModelBytes {
		return onnxModelIOSpec{}, fmt.Errorf("%w: invalid model file size", ErrInvalidAIModel)
	}
	return parseONNXModelIO(f, st.Size())
}

func parseONNXModelIO(rs io.ReadSeeker, size int64) (onnxModelIOSpec, error) {
	rawInputs, outputs, initializers, err := parseONNXGraphMeta(rs, size)
	if err != nil {
		return onnxModelIOSpec{}, err
	}
	return selectSegmentationIO(rawInputs, outputs, initializers)
}

func inspectONNXInpaintIO(modelPath string) (onnxInpaintIOSpec, error) {
	f, err := os.Open(modelPath)
	if err != nil {
		return onnxInpaintIOSpec{}, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return onnxInpaintIOSpec{}, err
	}
	if !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxONNXModelBytes {
		return onnxInpaintIOSpec{}, fmt.Errorf("%w: invalid model file size", ErrInvalidAIModel)
	}
	rawInputs, outputs, initializers, err := parseONNXGraphMeta(f, st.Size())
	if err != nil {
		return onnxInpaintIOSpec{}, err
	}
	return selectInpaintIO(rawInputs, outputs, initializers)
}

func parseONNXGraphMeta(rs io.ReadSeeker, size int64) ([]onnxTensorMeta, []onnxTensorMeta, map[string]struct{}, error) {
	if size <= 0 || size > maxONNXModelBytes {
		return nil, nil, nil, fmt.Errorf("%w: invalid model size", ErrInvalidAIModel)
	}
	r := newProtoReader(rs, size)
	var rawInputs, outputs []onnxTensorMeta
	var initializers map[string]struct{}
	foundGraph := false
	for r.pos < size {
		tag, err := r.readVarint(size)
		if err != nil {
			return nil, nil, nil, err
		}
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return nil, nil, nil, fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		if fieldNum == 7 && wireType == 2 {
			ln, err := r.readVarint(size)
			if err != nil {
				return nil, nil, nil, err
			}
			if ln > uint64(size-r.pos) {
				return nil, nil, nil, fmt.Errorf("%w: truncated graph", ErrInvalidAIModel)
			}
			gInputs, gOutputs, gInits, err := parseGraphProtoMeta(r, r.pos+int64(ln))
			if err != nil {
				return nil, nil, nil, err
			}
			rawInputs = append(rawInputs, gInputs...)
			outputs = append(outputs, gOutputs...)
			if initializers == nil {
				initializers = gInits
			} else {
				for k := range gInits {
					initializers[k] = struct{}{}
				}
			}
			foundGraph = true
			continue
		}
		if err := r.skipField(wireType, size); err != nil {
			return nil, nil, nil, err
		}
	}
	if !foundGraph {
		return nil, nil, nil, fmt.Errorf("%w: missing ONNX graph", ErrInvalidAIModel)
	}
	return rawInputs, outputs, initializers, nil
}

func parseGraphProtoMeta(r *protoReader, limit int64) ([]onnxTensorMeta, []onnxTensorMeta, map[string]struct{}, error) {
	const (
		maxONNXInitializers = 16384
		maxONNXIOEntries    = 256
	)
	initializers := make(map[string]struct{})
	var rawInputs []onnxTensorMeta
	var outputs []onnxTensorMeta

	for r.pos < limit {
		tag, err := r.readVarint(limit)
		if err != nil {
			return nil, nil, nil, err
		}
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return nil, nil, nil, fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		switch {
		case fieldNum == 5 && wireType == 2: // GraphProto.initializer (TensorProto)
			if len(initializers) >= maxONNXInitializers {
				return nil, nil, nil, fmt.Errorf("%w: too many initializers", ErrInvalidAIModel)
			}
			ln, err := r.readVarint(limit)
			if err != nil {
				return nil, nil, nil, err
			}
			if ln > uint64(limit-r.pos) {
				return nil, nil, nil, fmt.Errorf("%w: truncated initializer", ErrInvalidAIModel)
			}
			name, err := parseTensorName(r, r.pos+int64(ln))
			if err != nil {
				return nil, nil, nil, err
			}
			if name != "" {
				initializers[name] = struct{}{}
			}
		case fieldNum == 11 && wireType == 2: // GraphProto.input (ValueInfoProto)
			if len(rawInputs) >= maxONNXIOEntries {
				return nil, nil, nil, fmt.Errorf("%w: too many graph inputs", ErrInvalidAIModel)
			}
			ln, err := r.readVarint(limit)
			if err != nil {
				return nil, nil, nil, err
			}
			raw, err := r.readBytes(int64(ln), maxONNXValueInfoBytes, limit)
			if err != nil {
				return nil, nil, nil, err
			}
			meta, err := parseValueInfoProto(raw)
			if err != nil {
				return nil, nil, nil, err
			}
			rawInputs = append(rawInputs, meta)
		case fieldNum == 12 && wireType == 2: // GraphProto.output (ValueInfoProto)
			if len(outputs) >= maxONNXIOEntries {
				return nil, nil, nil, fmt.Errorf("%w: too many graph outputs", ErrInvalidAIModel)
			}
			ln, err := r.readVarint(limit)
			if err != nil {
				return nil, nil, nil, err
			}
			raw, err := r.readBytes(int64(ln), maxONNXValueInfoBytes, limit)
			if err != nil {
				return nil, nil, nil, err
			}
			meta, err := parseValueInfoProto(raw)
			if err != nil {
				return nil, nil, nil, err
			}
			outputs = append(outputs, meta)
		default:
			if err := r.skipField(wireType, limit); err != nil {
				return nil, nil, nil, err
			}
		}
	}

	return rawInputs, outputs, initializers, nil
}

func parseTensorName(r *protoReader, limit int64) (string, error) {
	var name string
	for r.pos < limit {
		tag, err := r.readVarint(limit)
		if err != nil {
			return "", err
		}
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return "", fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		if fieldNum == 8 && wireType == 2 { // TensorProto.name
			ln, err := r.readVarint(limit)
			if err != nil {
				return "", err
			}
			b, err := r.readBytes(int64(ln), maxONNXNameBytes, limit)
			if err != nil {
				return "", err
			}
			name = string(b)
			continue
		}
		if err := r.skipField(wireType, limit); err != nil {
			return "", err
		}
	}
	return name, nil
}

func sliceReadVarint(data []byte, pos int) (uint64, int, error) {
	var val uint64
	for i := 0; i < 10; i++ {
		if pos >= len(data) {
			return 0, pos, fmt.Errorf("%w: truncated protobuf", ErrInvalidAIModel)
		}
		b := data[pos]
		pos++
		if i == 9 && b > 1 {
			return 0, pos, fmt.Errorf("%w: varint overflow", ErrInvalidAIModel)
		}
		val |= uint64(b&0x7f) << (7 * i)
		if b < 0x80 {
			return val, pos, nil
		}
	}
	return 0, pos, fmt.Errorf("%w: varint too long", ErrInvalidAIModel)
}

func sliceSkipField(data []byte, pos int, wireType uint64) (int, error) {
	switch wireType {
	case 0:
		_, next, err := sliceReadVarint(data, pos)
		return next, err
	case 1:
		if pos+8 > len(data) {
			return pos, fmt.Errorf("%w: truncated fixed64", ErrInvalidAIModel)
		}
		return pos + 8, nil
	case 2:
		ln, next, err := sliceReadVarint(data, pos)
		if err != nil {
			return pos, err
		}
		if ln > uint64(len(data)-next) {
			return pos, fmt.Errorf("%w: truncated bytes", ErrInvalidAIModel)
		}
		return next + int(ln), nil
	case 5:
		if pos+4 > len(data) {
			return pos, fmt.Errorf("%w: truncated fixed32", ErrInvalidAIModel)
		}
		return pos + 4, nil
	default:
		return pos, fmt.Errorf("%w: unsupported protobuf wire type %d", ErrInvalidAIModel, wireType)
	}
}

func parseValueInfoProto(data []byte) (onnxTensorMeta, error) {
	var meta onnxTensorMeta
	pos := 0
	for pos < len(data) {
		tag, next, err := sliceReadVarint(data, pos)
		if err != nil {
			return meta, err
		}
		pos = next
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return meta, fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		switch {
		case fieldNum == 1 && wireType == 2:
			ln, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return meta, err
			}
			pos = next
			if ln > uint64(maxONNXNameBytes) || ln > uint64(len(data)-pos) {
				return meta, fmt.Errorf("%w: invalid tensor name length", ErrInvalidAIModel)
			}
			meta.Name = string(data[pos : pos+int(ln)])
			pos += int(ln)
		case fieldNum == 2 && wireType == 2:
			ln, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return meta, err
			}
			pos = next
			if ln > uint64(len(data)-pos) {
				return meta, fmt.Errorf("%w: truncated type proto", ErrInvalidAIModel)
			}
			if err := parseTypeProto(data[pos:pos+int(ln)], &meta); err != nil {
				return meta, err
			}
			pos += int(ln)
		default:
			pos, err = sliceSkipField(data, pos, wireType)
			if err != nil {
				return meta, err
			}
		}
	}
	return meta, nil
}

func parseTypeProto(data []byte, meta *onnxTensorMeta) error {
	pos := 0
	for pos < len(data) {
		tag, next, err := sliceReadVarint(data, pos)
		if err != nil {
			return err
		}
		pos = next
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		if fieldNum == 1 && wireType == 2 { // TypeProto.tensor_type
			ln, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return err
			}
			pos = next
			if ln > uint64(len(data)-pos) {
				return fmt.Errorf("%w: truncated tensor type", ErrInvalidAIModel)
			}
			if err := parseTensorTypeProto(data[pos:pos+int(ln)], meta); err != nil {
				return err
			}
			pos += int(ln)
			continue
		}
		pos, err = sliceSkipField(data, pos, wireType)
		if err != nil {
			return err
		}
	}
	return nil
}

func parseTensorTypeProto(data []byte, meta *onnxTensorMeta) error {
	pos := 0
	for pos < len(data) {
		tag, next, err := sliceReadVarint(data, pos)
		if err != nil {
			return err
		}
		pos = next
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		switch {
		case fieldNum == 1 && wireType == 0: // elem_type
			v, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return err
			}
			pos = next
			meta.ElemType = int32(v)
		case fieldNum == 2 && wireType == 2: // shape (TensorShapeProto)
			ln, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return err
			}
			pos = next
			if ln > uint64(len(data)-pos) {
				return fmt.Errorf("%w: truncated tensor shape", ErrInvalidAIModel)
			}
			dims, err := parseTensorShapeProto(data[pos : pos+int(ln)])
			if err != nil {
				return err
			}
			meta.Dims = dims
			pos += int(ln)
		default:
			pos, err = sliceSkipField(data, pos, wireType)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func parseTensorShapeProto(data []byte) ([]int64, error) {
	var dims []int64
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
		if fieldNum == 1 && wireType == 2 { // dim (Dimension)
			ln, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return nil, err
			}
			pos = next
			if ln > uint64(len(data)-pos) {
				return nil, fmt.Errorf("%w: truncated dimension", ErrInvalidAIModel)
			}
			dim, err := parseDimensionProto(data[pos : pos+int(ln)])
			if err != nil {
				return nil, err
			}
			dims = append(dims, dim)
			pos += int(ln)
			continue
		}
		pos, err = sliceSkipField(data, pos, wireType)
		if err != nil {
			return nil, err
		}
	}
	return dims, nil
}

func parseDimensionProto(data []byte) (int64, error) {
	var dim int64
	pos := 0
	for pos < len(data) {
		tag, next, err := sliceReadVarint(data, pos)
		if err != nil {
			return 0, err
		}
		pos = next
		fieldNum := tag >> 3
		wireType := tag & 7
		if fieldNum == 0 {
			return 0, fmt.Errorf("%w: invalid field number 0", ErrInvalidAIModel)
		}
		if fieldNum == 1 && wireType == 0 { // dim_value
			v, next, err := sliceReadVarint(data, pos)
			if err != nil {
				return 0, err
			}
			pos = next
			sv := int64(v)
			if sv > 0 {
				dim = sv
			}
			continue
		}
		pos, err = sliceSkipField(data, pos, wireType)
		if err != nil {
			return 0, err
		}
	}
	return dim, nil
}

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
