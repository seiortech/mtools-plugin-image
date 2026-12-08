package imgproc

import (
	"bytes"
	"errors"
	"math"
	"os"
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
	FormatGIF      ImageFormat = "gif"
	FormatBMP      ImageFormat = "bmp"
	FormatTIFF     ImageFormat = "tiff"
	FormatICO      ImageFormat = "ico"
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
	ErrEmptyInput            = errors.New("no input images selected")
	ErrUnsupportedFormat     = errors.New("unsupported image format")
	ErrInvalidDimensions     = errors.New("invalid target dimensions")
	ErrTargetUnreachable     = errors.New("cannot reach target file size")
	ErrMissingAIModel        = errors.New("AI background removal model not installed")
	ErrMissingInpaintModel   = errors.New("AI inpainting model not installed")
	ErrInvalidAIModel        = errors.New("invalid or incompatible ONNX model")
	ErrDownloadFailed        = errors.New("model download failed")
	ErrChecksumMismatch      = errors.New("downloaded model checksum mismatch")
	ErrInvalidOutputDir      = errors.New("invalid output directory")
	ErrEncodeFailed          = errors.New("image encode failed")
	ErrImageTooLarge         = errors.New("image exceeds maximum supported dimensions or file size")
	ErrInvalidHexColor       = errors.New("invalid hex color")
	ErrEmptyMask             = errors.New("object removal mask is empty")
	ErrInvalidEditOp         = errors.New("invalid edit operation")
	ErrUnknownAction         = errors.New("unknown action")
	ErrEmptyPrompt           = errors.New("prompt cannot be empty")
	ErrMissingAIProfile      = errors.New("AI model profile not found")
	ErrMissingAPIKey         = errors.New("API key required for this model profile")
	ErrInvalidEndpointURL    = errors.New("invalid AI endpoint URL")
	ErrAIProviderAuth        = errors.New("AI provider authentication failed")
	ErrAIProviderRateLimit   = errors.New("AI provider rate limit exceeded")
	ErrAIProviderFailed      = errors.New("AI prompt edit failed")
	ErrMissingLocalEngine    = errors.New("local AI engine (sd-cli) not installed")
	ErrMissingLocalModel     = errors.New("local AI model files not installed")
	ErrMissingAIResult       = errors.New("cached AI edit result is missing")
	ErrInsufficientDiskSpace = errors.New("insufficient free disk space")
)

type EncodeOptions struct {
	Quality         int
	FastPreview     bool
	Lossless        bool
	SkipOpaqueCheck bool
	ForTargetSearch bool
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
	if math.IsNaN(c.X) || math.IsInf(c.X, 0) ||
		math.IsNaN(c.Y) || math.IsInf(c.Y, 0) ||
		math.IsNaN(c.W) || math.IsInf(c.W, 0) ||
		math.IsNaN(c.H) || math.IsInf(c.H, 0) {
		return DefaultCropRect()
	}
	if c.W <= 0 || c.H <= 0 {
		return DefaultCropRect()
	}
	if c.X < 0 {
		c.W += c.X
		c.X = 0
	}
	if c.Y < 0 {
		c.H += c.Y
		c.Y = 0
	}
	if c.W <= 0 || c.H <= 0 {
		return DefaultCropRect()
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
	Mode               BGRemoveMode
	Tolerance          int    // 1..100
	Feather            int    // 0..30
	KeyR               uint8  // for color_key
	KeyG               uint8  // for color_key
	KeyB               uint8  // for color_key
	BgFill             string // "transparent", "white", "sage", "solid", "gradient", "image"
	BgColorHex         string
	BgGradHex2         string
	BgGradAngle        int
	BgImagePath        string
	BgImageBlur        float64
	ModelPath          string
	RuntimePath        string
	DataDir            string
	SharedToolsDir     string
	ModelPreset        string
	DecontaminateEdges bool
	EdgeShift          int // -4..4 px (erode/dilate)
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
	ApplyEdits     bool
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
	case "gif":
		return FormatGIF, nil
	case "bmp":
		return FormatBMP, nil
	case "tif", "tiff":
		return FormatTIFF, nil
	case "ico":
		return FormatICO, nil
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
	case ".gif":
		return FormatGIF
	case ".bmp":
		return FormatBMP
	case ".tif", ".tiff":
		return FormatTIFF
	case ".ico":
		return FormatICO
	default:
		return ""
	}
}

// DetectFormatFromBytes sniffs image container magic bytes from a file header.
func DetectFormatFromBytes(head []byte) ImageFormat {
	switch {
	case len(head) >= 8 && bytes.Equal(head[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return FormatPNG
	case len(head) >= 3 && head[0] == 0xff && head[1] == 0xd8 && head[2] == 0xff:
		return FormatJPG
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return FormatWebP
	case len(head) >= 12 && string(head[4:8]) == "ftyp" &&
		(bytes.Contains(head[8:min(len(head), 32)], []byte("avif")) || bytes.Contains(head[8:min(len(head), 32)], []byte("avis"))):
		return FormatAVIF
	case len(head) >= 6 && (string(head[:6]) == "GIF87a" || string(head[:6]) == "GIF89a"):
		return FormatGIF
	case len(head) >= 2 && head[0] == 'B' && head[1] == 'M':
		return FormatBMP
	case len(head) >= 4 && ((head[0] == 'I' && head[1] == 'I' && head[2] == 42 && head[3] == 0) ||
		(head[0] == 'M' && head[1] == 'M' && head[2] == 0 && head[3] == 42)):
		return FormatTIFF
	case len(head) >= 4 && head[0] == 0 && head[1] == 0 && head[2] == 1 && head[3] == 0:
		return FormatICO
	case isValidSVG(head):
		return FormatSVG
	default:
		return ""
	}
}

// DetectFormatFromFile sniffs magic bytes first and falls back to extension.
func DetectFormatFromFile(path string) ImageFormat {
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		var buf [4096]byte
		n, _ := f.Read(buf[:])
		if fmtByMagic := DetectFormatFromBytes(buf[:n]); fmtByMagic != "" {
			return fmtByMagic
		}
	}
	return DetectFormatFromExt(path)
}

func IsSupportedExt(path string) bool {
	return DetectFormatFromExt(path) != ""
}

// ExpandHomePath expands a leading "~", "~/", or "~\" to the current user's home directory.
func ExpandHomePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			return h
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			return filepath.Join(h, p[2:])
		}
	}
	return p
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
	case FormatGIF:
		return ".gif"
	case FormatBMP:
		return ".bmp"
	case FormatTIFF:
		return ".tiff"
	case FormatICO:
		return ".ico"
	default:
		return ""
	}
}
