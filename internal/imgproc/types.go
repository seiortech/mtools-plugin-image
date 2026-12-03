package imgproc

import (
	"errors"
	"path/filepath"
	"strings"
)

type ImageFormat string

const (
	FormatOriginal ImageFormat = "original"
	FormatWebP     ImageFormat = "webp"
	FormatAVIF     ImageFormat = "avif"
	FormatPNG      ImageFormat = "png"
	FormatJPG      ImageFormat = "jpg"
	FormatSVG      ImageFormat = "svg"
)

type ResizeMode string

const (
	ResizeNone    ResizeMode = "none"
	ResizeFit     ResizeMode = "fit"
	ResizeExact   ResizeMode = "exact"
	ResizePercent ResizeMode = "percent"
)

type BGRemoveMode string

const (
	BGRemoveCornerFlood    BGRemoveMode = "corner_flood"
	BGRemovePaperLuminance BGRemoveMode = "paper_luminance"
	BGRemoveColorKey       BGRemoveMode = "color_key"
	BGRemoveAISubject      BGRemoveMode = "ai_subject"
)

var (
	ErrEmptyInput          = errors.New("no input images selected")
	ErrUnsupportedFormat   = errors.New("unsupported image format")
	ErrInvalidDimensions   = errors.New("invalid target dimensions")
	ErrTargetUnreachable   = errors.New("cannot reach target file size")
	ErrMissingAIModel      = errors.New("AI background removal model not installed")
	ErrMissingInpaintModel = errors.New("AI inpainting model not installed")
	ErrInvalidAIModel      = errors.New("invalid or incompatible ONNX model")
	ErrDownloadFailed      = errors.New("model download failed")
	ErrChecksumMismatch    = errors.New("downloaded model checksum mismatch")
	ErrInvalidOutputDir    = errors.New("invalid output directory")
	ErrEncodeFailed        = errors.New("image encode failed")
	ErrImageTooLarge       = errors.New("image exceeds maximum supported dimensions or file size")
	ErrInvalidHexColor     = errors.New("invalid hex color")
	ErrEmptyMask           = errors.New("object removal mask is empty")
	ErrInvalidEditOp       = errors.New("invalid edit operation")
)

type EncodeOptions struct {
	Quality     int
	FastPreview bool
}

type CropRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

func DefaultCropRect() CropRect {
	return CropRect{X: 0, Y: 0, W: 1, H: 1}
}

func (c CropRect) Clamp() CropRect {
	if c.W <= 0 || c.H <= 0 {
		return DefaultCropRect()
	}
	if c.X < 0 {
		c.X = 0
	}
	if c.Y < 0 {
		c.Y = 0
	}
	if c.X >= 1 {
		c.X = 0
	}
	if c.Y >= 1 {
		c.Y = 0
	}
	if c.X+c.W > 1 {
		c.W = 1 - c.X
	}
	if c.Y+c.H > 1 {
		c.H = 1 - c.Y
	}
	return c
}

func (c CropRect) IsFull() bool {
	c = c.Clamp()
	return c.X <= 0.001 && c.Y <= 0.001 && c.W >= 0.999 && c.H >= 0.999
}

type MetadataSummary struct {
	HasEXIF     bool
	HasGPS      bool
	HasXMP      bool
	HasICC      bool
	Orientation int
	Camera      string
	DateTaken   string
	GPSLabel    string
	TagCount    int
}

func (m MetadataSummary) HasPrivacyRisk() bool {
	return m.HasEXIF || m.HasGPS || m.HasXMP || m.TagCount > 0
}

type ImageItem struct {
	Path         string
	Name         string
	SizeBytes    int64
	Format       ImageFormat
	Width        int
	Height       int
	Meta         MetadataSummary
	Crop         CropRect
	RotateDeg    int
	FlipH        bool
	Edits        EditStack
	PreviewAsset string
}

type ResizeSpec struct {
	Mode       ResizeMode
	Width      int
	Height     int
	Percent    float64
	KeepAspect bool
}

type BGRemoveSpec struct {
	Mode           BGRemoveMode
	Tolerance      int    // 1..100
	Feather        int    // 0..30
	KeyR           uint8  // for color_key
	KeyG           uint8  // for color_key
	KeyB           uint8  // for color_key
	BgFill         string // "transparent", "white", "sage", "solid", "gradient", "image"
	BgColorHex     string
	BgGradHex2     string
	BgGradAngle    int
	BgImagePath    string
	BgImageBlur    float64
	ModelPath      string
	RuntimePath    string
	DataDir        string
	SharedToolsDir string
}

type BatchSpec struct {
	Mode           string // "compress", "resize_crop", "strip_exif", "remove_bg", "edit"
	Items          []ImageItem
	TargetFormat   ImageFormat
	Quality        int
	TargetMaxBytes int64
	AutoDownscale  bool
	SkipIfLarger   bool
	Resize         ResizeSpec
	BGRemove       BGRemoveSpec
	EditAI         InpaintAISpec
	StripMetadata  bool
	AutoOrient     bool
	PreserveICC    bool
	LosslessStrip  bool
	Overwrite      bool
	OutDir         string
	Suffix         string
}

type BatchItemResult struct {
	InputPath   string
	OutputPath  string
	InputBytes  int64
	OutputBytes int64
	Skipped     bool
	Err         error
}

type BatchSummary struct {
	Results          []BatchItemResult
	TotalInputBytes  int64
	TotalOutputBytes int64
	Succeeded        int
	Failed           int
	Skipped          int
}

func ParseImageFormat(s string) (ImageFormat, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "original":
		return FormatOriginal, nil
	case "webp":
		return FormatWebP, nil
	case "avif":
		return FormatAVIF, nil
	case "png":
		return FormatPNG, nil
	case "jpg", "jpeg":
		return FormatJPG, nil
	case "svg":
		return FormatSVG, nil
	default:
		return "", ErrUnsupportedFormat
	}
}

func DetectFormatFromExt(path string) ImageFormat {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".webp":
		return FormatWebP
	case ".avif":
		return FormatAVIF
	case ".png":
		return FormatPNG
	case ".jpg", ".jpeg":
		return FormatJPG
	case ".svg":
		return FormatSVG
	default:
		return ""
	}
}

func FormatExt(f ImageFormat) string {
	switch f {
	case FormatWebP:
		return ".webp"
	case FormatAVIF:
		return ".avif"
	case FormatPNG:
		return ".png"
	case FormatJPG:
		return ".jpg"
	case FormatSVG:
		return ".svg"
	default:
		return ""
	}
}
