package imgproc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"regexp"
)

var (
	pngMagic = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	svgCommentRe  = regexp.MustCompile(`(?s)<!--.*?-->`)
	svgMetadataRe = regexp.MustCompile(`(?is)<metadata\b[^>]*>.*?</metadata>`)
)

// StripMetadataLossless removes EXIF, XMP, IPTC, comments, and (optionally) ICC
// profiles from JPEG, PNG, WebP, and SVG files without re-encoding pixel data.
func StripMetadataLossless(src []byte, format ImageFormat, preserveICC bool) ([]byte, error) {
	switch format {
	case FormatJPG:
		return stripJPEG(src, preserveICC)
	case FormatPNG:
		return stripPNG(src, preserveICC)
	case FormatWebP:
		return stripWebP(src, preserveICC)
	case FormatSVG:
		out := svgMetadataRe.ReplaceAll(src, nil)
		out = svgCommentRe.ReplaceAll(out, nil)
		return out, nil
	default:
		return nil, ErrUnsupportedFormat
	}
}

func stripJPEG(src []byte, preserveICC bool) ([]byte, error) {
	if len(src) < 4 || src[0] != 0xff || src[1] != 0xd8 {
		return nil, errors.New("not a valid JPEG stream")
	}
	var out bytes.Buffer
	out.Grow(len(src))
	out.Write([]byte{0xff, 0xd8})

	i := 2
	for i < len(src) {
		if src[i] != 0xff {
			return nil, errors.New("corrupt JPEG marker")
		}
		for i < len(src) && src[i] == 0xff {
			i++
		}
		if i >= len(src) {
			break
		}
		marker := src[i]
		i++

		// Standalone markers without length
		if marker == 0x00 || (marker >= 0xd0 && marker <= 0xd7) || marker == 0x01 {
			out.WriteByte(0xff)
			out.WriteByte(marker)
			continue
		}
		// EOI
		if marker == 0xd9 {
			out.Write([]byte{0xff, 0xd9})
			break
		}
		if i+2 > len(src) {
			return nil, errors.New("truncated JPEG segment")
		}
		segLen := int(binary.BigEndian.Uint16(src[i : i+2]))
		if segLen < 2 || i+segLen > len(src) {
			return nil, errors.New("invalid JPEG segment length")
		}

		// SOS: copy header and all remaining entropy-coded scan data until EOI.
		if marker == 0xda {
			out.WriteByte(0xff)
			out.WriteByte(marker)
			out.Write(src[i:])
			break
		}

		drop := false
		switch {
		case marker == 0xe1: // APP1: EXIF / XMP
			drop = true
		case marker == 0xe2: // APP2: ICC_PROFILE (keep only if preserveICC)
			if !preserveICC {
				drop = true
			}
		case marker >= 0xe3 && marker <= 0xef: // APP3..APP15 (IPTC, Adobe, etc.)
			drop = true
		case marker == 0xfe: // COM: comment
			drop = true
		}

		if !drop {
			out.WriteByte(0xff)
			out.WriteByte(marker)
			out.Write(src[i : i+segLen])
		}
		i += segLen
	}
	return out.Bytes(), nil
}

func stripPNG(src []byte, preserveICC bool) ([]byte, error) {
	if len(src) < len(pngMagic) || !bytes.Equal(src[:len(pngMagic)], pngMagic) {
		return nil, errors.New("not a valid PNG stream")
	}
	var out bytes.Buffer
	out.Grow(len(src))
	out.Write(pngMagic)

	i := len(pngMagic)
	for i+12 <= len(src) {
		chunkLen := int(binary.BigEndian.Uint32(src[i : i+4]))
		chunkType := string(src[i+4 : i+8])
		total := 12 + chunkLen
		if chunkLen < 0 || i+total > len(src) {
			return nil, errors.New("corrupt PNG chunk")
		}
		drop := false
		switch chunkType {
		case "eXIf", "tEXt", "iTXt", "zTXt", "tIME":
			drop = true
		case "iCCP":
			if !preserveICC {
				drop = true
			}
		}
		if !drop {
			out.Write(src[i : i+total])
		}
		i += total
		if chunkType == "IEND" {
			break
		}
	}
	return out.Bytes(), nil
}

func stripWebP(src []byte, preserveICC bool) ([]byte, error) {
	if len(src) < 12 || string(src[0:4]) != "RIFF" || string(src[8:12]) != "WEBP" {
		return nil, errors.New("not a valid WebP RIFF stream")
	}
	var body bytes.Buffer
	body.Grow(len(src))
	body.WriteString("WEBP")

	i := 12
	for i+8 <= len(src) {
		fourCC := string(src[i : i+4])
		chunkSize := int(binary.LittleEndian.Uint32(src[i+4 : i+8]))
		padded := chunkSize + (chunkSize & 1)
		if chunkSize < 0 || i+8+padded > len(src) {
			return nil, errors.New("corrupt WebP chunk")
		}
		drop := false
		switch fourCC {
		case "EXIF", "XMP ":
			drop = true
		case "ICCP":
			if !preserveICC {
				drop = true
			}
		}
		if !drop {
			chunk := make([]byte, 8+padded)
			copy(chunk, src[i:i+8+padded])
			if fourCC == "VP8X" && chunkSize >= 10 {
				// Clear EXIF (0x08) and XMP (0x04) flags; clear ICC (0x20) unless preserved.
				chunk[8] &^= 0x08 | 0x04
				if !preserveICC {
					chunk[8] &^= 0x20
				}
			}
			body.Write(chunk)
		}
		i += 8 + padded
	}

	var out bytes.Buffer
	out.Grow(8 + body.Len())
	out.WriteString("RIFF")
	var sz [4]byte
	binary.LittleEndian.PutUint32(sz[:], uint32(body.Len()))
	out.Write(sz[:])
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

// ApplyOrientation transforms pixels according to EXIF Orientation (1..8)
// so that stripping the EXIF Orientation tag preserves upright display.
func ApplyOrientation(src image.Image, orientation int) image.Image {
	if src == nil || orientation <= 1 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	switch orientation {
	case 2: // Flip horizontal
		dst := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(w-1-x, y, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 3: // Rotate 180
		dst := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(w-1-x, h-1-y, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 4: // Flip vertical
		dst := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(x, h-1-y, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 5: // Transpose (FlipH + Rotate 270 CW)
		dst := image.NewNRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(y, x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 6: // Rotate 90 CW
		dst := image.NewNRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(h-1-y, x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 7: // Transverse (FlipH + Rotate 90 CW)
		dst := image.NewNRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(h-1-y, w-1-x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	case 8: // Rotate 270 CW (90 CCW)
		dst := image.NewNRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(y, w-1-x, src.At(b.Min.X+x, b.Min.Y+y))
			}
		}
		return dst
	default:
		return src
	}
}

// FlattenOpaque composites transparent pixels over a solid background color (used before JPEG encode).
func FlattenOpaque(src image.Image, bg color.RGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	bgR, bgG, bgB := float64(bg.R), float64(bg.G), float64(bg.B)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			af := float64(a) / 65535.0
			rf := float64(r>>8)*af + bgR*(1-af)
			gf := float64(g>>8)*af + bgG*(1-af)
			bf := float64(bl>>8)*af + bgB*(1-af)
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(rf + 0.5),
				G: uint8(gf + 0.5),
				B: uint8(bf + 0.5),
				A: 255,
			})
		}
	}
	return dst
}
