package imgproc

import (
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/bep/imagemeta"
	_ "github.com/gen2brain/avif"
	_ "github.com/gen2brain/webp"
	_ "golang.org/x/image/webp"
)

var (
	svgWidthRe   = regexp.MustCompile(`\bwidth\s*=\s*["']([0-9]+(?:\.[0-9]+)?)`)
	svgHeightRe  = regexp.MustCompile(`\bheight\s*=\s*["']([0-9]+(?:\.[0-9]+)?)`)
	svgViewBoxRe = regexp.MustCompile(`\bviewBox\s*=\s*["']\s*[-0-9.]+\s+[-0-9.]+\s+([0-9]+(?:\.[0-9]+)?)\s+([0-9]+(?:\.[0-9]+)?)`)
)

// ProbeFile inspects an image file's format, dimensions, size, and EXIF/XMP/GPS metadata
// without decoding the full pixel buffer.
func ProbeFile(path string) (ImageItem, error) {
	info, err := os.Stat(path)
	if err != nil {
		return ImageItem{}, err
	}
	if !info.Mode().IsRegular() {
		return ImageItem{}, fmt.Errorf("%w: not a regular file", ErrUnsupportedFormat)
	}

	fmtKind := DetectFormatFromExt(path)
	if fmtKind == "" {
		return ImageItem{}, fmt.Errorf("%w: %s", ErrUnsupportedFormat, filepath.Ext(path))
	}

	item := ImageItem{
		Path:      path,
		Name:      filepath.Base(path),
		SizeBytes: info.Size(),
		Format:    fmtKind,
		Crop:      DefaultCropRect(),
	}

	if fmtKind == FormatSVG {
		data, err := os.ReadFile(path)
		if err != nil {
			return ImageItem{}, err
		}
		w, h := parseSVGDimensions(data)
		item.Width = w
		item.Height = h
		if svgCommentRe.Match(data) || svgMetadataRe.Match(data) {
			item.Meta.HasXMP = true
			item.Meta.TagCount = 1
		}
		return item, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return ImageItem{}, err
	}
	defer f.Close()

	if imFmt, ok := toImagemetaFormat(fmtKind); ok {
		var makeStr, modelStr string
		var latStr, lonStr string
		meta := MetadataSummary{Orientation: 1}

		res, err := imagemeta.Decode(imagemeta.Options{
			R:           f,
			ImageFormat: imFmt,
			Sources:     imagemeta.EXIF | imagemeta.IPTC | imagemeta.XMP | imagemeta.CONFIG,
			ShouldHandleTag: func(ti imagemeta.TagInfo) bool {
				return true
			},
			HandleTag: func(ti imagemeta.TagInfo) error {
				meta.TagCount++
				switch ti.Source {
				case imagemeta.EXIF:
					meta.HasEXIF = true
				case imagemeta.XMP:
					meta.HasXMP = true
				case imagemeta.IPTC:
					meta.HasEXIF = true
				}
				switch ti.Tag {
				case "Orientation":
					if v, ok := ti.Value.(uint16); ok && v >= 1 && v <= 8 {
						meta.Orientation = int(v)
					} else if v, ok := ti.Value.(int); ok && v >= 1 && v <= 8 {
						meta.Orientation = v
					} else if s := fmt.Sprint(ti.Value); s != "" {
						if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= 8 {
							meta.Orientation = n
						}
					}
				case "Make":
					makeStr = strings.TrimSpace(fmt.Sprint(ti.Value))
				case "Model":
					modelStr = strings.TrimSpace(fmt.Sprint(ti.Value))
				case "DateTimeOriginal", "CreateDate":
					if meta.DateTaken == "" {
						meta.DateTaken = strings.TrimSpace(fmt.Sprint(ti.Value))
					}
				case "GPSLatitude":
					meta.HasGPS = true
					latStr = fmt.Sprint(ti.Value)
				case "GPSLongitude":
					meta.HasGPS = true
					lonStr = fmt.Sprint(ti.Value)
				}
				return nil
			},
		})
		if err == nil {
			item.Width = res.ImageConfig.Width
			item.Height = res.ImageConfig.Height
		}
		if makeStr != "" || modelStr != "" {
			if strings.HasPrefix(strings.ToLower(modelStr), strings.ToLower(makeStr)) {
				meta.Camera = modelStr
			} else {
				meta.Camera = strings.TrimSpace(makeStr + " " + modelStr)
			}
		}
		if meta.HasGPS {
			if latStr != "" && lonStr != "" {
				meta.GPSLabel = latStr + ", " + lonStr
			} else {
				meta.GPSLabel = "GPS coordinates embedded"
			}
		}
		item.Meta = meta
	}

	if item.Width == 0 || item.Height == 0 {
		if _, err := f.Seek(0, 0); err == nil {
			if cfg, _, err := image.DecodeConfig(f); err == nil {
				item.Width = cfg.Width
				item.Height = cfg.Height
			}
		}
	}

	return item, nil
}

func toImagemetaFormat(f ImageFormat) (imagemeta.ImageFormat, bool) {
	switch f {
	case FormatJPG:
		return imagemeta.JPEG, true
	case FormatPNG:
		return imagemeta.PNG, true
	case FormatWebP:
		return imagemeta.WebP, true
	case FormatAVIF:
		return imagemeta.AVIF, true
	default:
		return 0, false
	}
}

func parseSVGDimensions(data []byte) (int, int) {
	w, h := 0, 0
	if m := svgWidthRe.FindSubmatch(data); len(m) == 2 {
		if v, err := strconv.ParseFloat(string(m[1]), 64); err == nil && v > 0 {
			w = int(v + 0.5)
		}
	}
	if m := svgHeightRe.FindSubmatch(data); len(m) == 2 {
		if v, err := strconv.ParseFloat(string(m[1]), 64); err == nil && v > 0 {
			h = int(v + 0.5)
		}
	}
	if w == 0 || h == 0 {
		if m := svgViewBoxRe.FindSubmatch(data); len(m) == 3 {
			if vw, err := strconv.ParseFloat(string(m[1]), 64); err == nil && vw > 0 && w == 0 {
				w = int(vw + 0.5)
			}
			if vh, err := strconv.ParseFloat(string(m[2]), 64); err == nil && vh > 0 && h == 0 {
				h = int(vh + 0.5)
			}
		}
	}
	if w <= 0 {
		w = 512
	}
	if h <= 0 {
		h = 512
	}
	return w, h
}
