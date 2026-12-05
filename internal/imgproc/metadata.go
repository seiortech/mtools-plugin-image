package imgproc

import (
	"bytes"
	"encoding/binary"
	"fmt"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bep/imagemeta"
)

var (
	svgTagRe     = regexp.MustCompile(`(?is)<svg\b[^>]*>`)
	svgWidthRe   = regexp.MustCompile(`\bwidth\s*=\s*["']\s*([0-9]+(?:\.[0-9]+)?)\s*(px)?\s*["']`)
	svgHeightRe  = regexp.MustCompile(`\bheight\s*=\s*["']\s*([0-9]+(?:\.[0-9]+)?)\s*(px)?\s*["']`)
	svgViewBoxRe = regexp.MustCompile(`\bviewBox\s*=\s*["']\s*[-+0-9.eE]+[\s,]+[-+0-9.eE]+[\s,]+([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)[\s,]+([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)`)
)

// ProbeFile inspects an image file's format, dimensions, size, and EXIF/XMP/GPS/ICC metadata
// without decoding the full pixel buffer.
func ProbeFile(path string) (ImageItem, error) {
	info, err := os.Stat(path)
	if err != nil {
		return ImageItem{}, err
	}
	if !info.Mode().IsRegular() {
		return ImageItem{}, fmt.Errorf("%w: not a regular file", ErrUnsupportedFormat)
	}

	fmtKind := DetectFormatFromFile(path)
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
		if info.Size() > MaxSVGFileBytes {
			return ImageItem{}, ErrImageTooLarge
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return ImageItem{}, err
		}
		if !isValidSVG(data) {
			return ImageItem{}, fmt.Errorf("%w: invalid SVG markup", ErrUnsupportedFormat)
		}
		w, h := parseSVGDimensions(data)
		item.Width = w
		item.Height = h
		if svgCommentRe.Match(data) || svgMetadataRe.Match(data) || svgRDFRe.Match(data) || svgSodipodiRe.Match(data) {
			item.Meta.HasXMP = true
			item.Meta.TagCount = 1
		}
		return item, nil
	}

	if info.Size() > MaxRawFileBytes {
		return ImageItem{}, ErrImageTooLarge
	}

	f, err := os.Open(path)
	if err != nil {
		return ImageItem{}, err
	}
	defer f.Close()

	if imFmt, ok := toImagemetaFormat(fmtKind); ok {
		var makeStr, modelStr string
		var latStr, lonStr, latRef, lonRef string
		meta := MetadataSummary{Orientation: 1}

		res, err := imagemeta.Decode(imagemeta.Options{
			R:           f,
			ImageFormat: imFmt,
			Timeout:     2 * time.Second,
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
				case "GPSLatitudeRef":
					latRef = strings.TrimSpace(fmt.Sprint(ti.Value))
				case "GPSLongitudeRef":
					lonRef = strings.TrimSpace(fmt.Sprint(ti.Value))
				case "GPSAltitude", "GPSPosition", "GPSImgDirection":
					meta.HasGPS = true
				}
				return nil
			},
		})
		if err == nil {
			item.Width = res.ImageConfig.Width
			item.Height = res.ImageConfig.Height
			// bep/imagemeta already rotates AVIF ImageConfig by irot, and DecodeImage
			// enables avif.Options{AutoRotate: true}, so prevent double-swap.
			if fmtKind == FormatAVIF {
				meta.Orientation = 1
			}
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
				if latRef != "" {
					latStr += " " + latRef
				}
				if lonRef != "" {
					lonStr += " " + lonRef
				}
				meta.GPSLabel = latStr + ", " + lonStr
			} else {
				meta.GPSLabel = "GPS coordinates embedded"
			}
		}
		item.Meta = meta
	}

	if item.Width == 0 || item.Height == 0 {
		if _, err := f.Seek(0, io.SeekStart); err == nil {
			if cfg, err := decodeImageConfig(f, fmtKind); err == nil {
				item.Width = cfg.Width
				item.Height = cfg.Height
			}
		}
	}

	if item.Width <= 0 || item.Height <= 0 {
		return ImageItem{}, fmt.Errorf("%w: unreadable or corrupt image", ErrUnsupportedFormat)
	}
	if err := validateImageDimensions(item.Width, item.Height); err != nil {
		return ImageItem{}, err
	}

	item.Meta.HasICC = detectHasICC(f, fmtKind)
	return item, nil
}

func detectHasICC(r io.ReadSeeker, fmtKind ImageFormat) bool {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return false
	}
	// Stream up to 4 MiB of header/segment data so large EXIF/APP13 segments don't hide APP2/iCCP.
	const maxScanBytes = 4 << 20
	buf, err := io.ReadAll(io.LimitReader(r, maxScanBytes))
	if err != nil && len(buf) == 0 {
		return false
	}
	switch fmtKind {
	case FormatJPG:
		if len(buf) < 4 || buf[0] != 0xff || buf[1] != 0xd8 {
			return false
		}
		i := 2
		for i < len(buf) {
			if buf[i] != 0xff {
				return false
			}
			for i < len(buf) && buf[i] == 0xff {
				i++
			}
			if i >= len(buf) {
				return false
			}
			marker := buf[i]
			i++
			if marker == 0x00 || (marker >= 0xd0 && marker <= 0xd7) || marker == 0x01 {
				continue
			}
			if marker == 0xd9 || marker == 0xda {
				return false
			}
			if i+2 > len(buf) {
				return false
			}
			segLen := int(binary.BigEndian.Uint16(buf[i : i+2]))
			if segLen < 2 || i+segLen > len(buf) {
				return false
			}
			if marker == 0xe2 && segLen >= 14 && bytes.HasPrefix(buf[i+2:i+segLen], []byte("ICC_PROFILE\x00")) {
				return true
			}
			i += segLen
		}
	case FormatPNG:
		if len(buf) < len(pngMagic) || !bytes.Equal(buf[:len(pngMagic)], pngMagic) {
			return false
		}
		i := len(pngMagic)
		for i+12 <= len(buf) {
			chunkLen := uint64(binary.BigEndian.Uint32(buf[i : i+4]))
			chunkType := string(buf[i+4 : i+8])
			if chunkType == "iCCP" {
				return true
			}
			if chunkType == "IDAT" || chunkType == "IEND" {
				return false
			}
			if chunkLen > uint64(len(buf)-i-12) {
				return false
			}
			i += 12 + int(chunkLen)
		}
	case FormatWebP:
		if len(buf) < 12 || string(buf[0:4]) != "RIFF" || string(buf[8:12]) != "WEBP" {
			return false
		}
		i := 12
		for i+8 <= len(buf) {
			fourCC := string(buf[i : i+4])
			chunkSize := uint64(binary.LittleEndian.Uint32(buf[i+4 : i+8]))
			padded := chunkSize + (chunkSize & 1)
			if fourCC == "ICCP" {
				return true
			}
			if fourCC == "VP8X" && chunkSize >= 10 && i+9 <= len(buf) {
				if buf[i+8]&0x20 != 0 {
					return true
				}
			}
			if padded > uint64(len(buf)-i-8) {
				return false
			}
			i += 8 + int(padded)
		}
	case FormatAVIF:
		return bytes.Contains(buf, []byte("colrprof")) || bytes.Contains(buf, []byte("colrrICC"))
	}
	return false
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
	tag := svgTagRe.Find(data)
	if len(tag) == 0 {
		tag = data[:min(len(data), 4096)]
	}
	w, h := 0, 0
	if m := svgWidthRe.FindSubmatch(tag); len(m) >= 2 {
		if v, err := strconv.ParseFloat(string(m[1]), 64); err == nil && v > 0 && v <= MaxDecodeEdge {
			w = int(v + 0.5)
		}
	}
	if m := svgHeightRe.FindSubmatch(tag); len(m) >= 2 {
		if v, err := strconv.ParseFloat(string(m[1]), 64); err == nil && v > 0 && v <= MaxDecodeEdge {
			h = int(v + 0.5)
		}
	}
	if w == 0 || h == 0 {
		if m := svgViewBoxRe.FindSubmatch(tag); len(m) == 3 {
			if vw, err := strconv.ParseFloat(string(m[1]), 64); err == nil && vw > 0 && vw <= MaxDecodeEdge && w == 0 {
				w = int(vw + 0.5)
			}
			if vh, err := strconv.ParseFloat(string(m[2]), 64); err == nil && vh > 0 && vh <= MaxDecodeEdge && h == 0 {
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
