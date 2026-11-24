package imgproc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"regexp"

	"github.com/disintegration/imaging"
)

var (
	pngMagic      = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	svgCommentRe  = regexp.MustCompile(`(?s)<!--.*?-->`)
	svgMetadataRe = regexp.MustCompile(`(?is)<metadata\b[^>]*>.*?</metadata>`)
	iccPrefix     = []byte("ICC_PROFILE\x00")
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
		case marker == 0xe2: // APP2: keep only ICC_PROFILE\0 when preserveICC is true (strip MPF/FlashPix)
			payload := src[i+2 : i+segLen]
			if !preserveICC || !bytes.HasPrefix(payload, iccPrefix) {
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
		chunkLen := uint64(binary.BigEndian.Uint32(src[i : i+4]))
		chunkType := string(src[i+4 : i+8])
		if chunkLen > uint64(len(src)-i-12) {
			return nil, errors.New("corrupt PNG chunk")
		}
		total := 12 + int(chunkLen)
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
	var out bytes.Buffer
	out.Grow(len(src))
	out.WriteString("RIFF\x00\x00\x00\x00WEBP")

	var vp8xBuf [64]byte
	i := 12
	for i+8 <= len(src) {
		fourCC := string(src[i : i+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(src[i+4 : i+8]))
		padded := chunkSize + (chunkSize & 1)
		if padded > uint64(len(src)-i-8) {
			return nil, errors.New("corrupt WebP chunk")
		}
		total := 8 + int(padded)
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
			if fourCC == "VP8X" && chunkSize >= 10 && total <= len(vp8xBuf) {
				copy(vp8xBuf[:total], src[i:i+total])
				// Clear EXIF (0x08) and XMP (0x04) flags; clear ICC (0x20) unless preserved.
				vp8xBuf[8] &^= 0x08 | 0x04
				if !preserveICC {
					vp8xBuf[8] &^= 0x20
				}
				out.Write(vp8xBuf[:total])
			} else {
				out.Write(src[i : i+total])
			}
		}
		i += total
	}

	b := out.Bytes()
	binary.LittleEndian.PutUint32(b[4:8], uint32(len(b)-8))
	return b, nil
}

// ApplyOrientation transforms pixels according to EXIF Orientation (1..8)
// so that stripping the EXIF Orientation tag preserves upright display.
func ApplyOrientation(src image.Image, orientation int) image.Image {
	if src == nil || orientation <= 1 || orientation > 8 {
		return src
	}
	switch orientation {
	case 2: // Flip horizontal
		return imaging.FlipH(src)
	case 3: // Rotate 180
		return imaging.Rotate180(src)
	case 4: // Flip vertical
		return imaging.FlipV(src)
	case 5: // Transpose (FlipH + Rotate 270 CW)
		return imaging.Transpose(src)
	case 6: // Rotate 90 CW (imaging rotates CCW)
		return imaging.Rotate270(src)
	case 7: // Transverse (FlipH + Rotate 90 CW)
		return imaging.Transverse(src)
	case 8: // Rotate 270 CW (90 CCW)
		return imaging.Rotate90(src)
	default:
		return src
	}
}

func isOpaqueImage(src image.Image) bool {
	switch im := src.(type) {
	case *image.YCbCr, *image.Gray, *image.Gray16, *image.CMYK:
		return true
	case interface{ Opaque() bool }:
		return im.Opaque()
	default:
		return false
	}
}

// FlattenOpaque composites transparent pixels over a solid background color (used before JPEG encode).
func FlattenOpaque(src image.Image, bg color.RGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	bgR, bgG, bgB := uint32(bg.R), uint32(bg.G), uint32(bg.B)

	switch s := src.(type) {
	case *image.NRGBA:
		for y := 0; y < h; y++ {
			srcOff := (b.Min.Y+y-s.Rect.Min.Y)*s.Stride + (b.Min.X-s.Rect.Min.X)*4
			dstOff := y * dst.Stride
			for x := 0; x < w; x++ {
				sp := s.Pix[srcOff : srcOff+4 : srcOff+4]
				dp := dst.Pix[dstOff : dstOff+4 : dstOff+4]
				a := uint32(sp[3])
				switch a {
				case 255:
					dp[0], dp[1], dp[2], dp[3] = sp[0], sp[1], sp[2], 255
				case 0:
					dp[0], dp[1], dp[2], dp[3] = uint8(bgR), uint8(bgG), uint8(bgB), 255
				default:
					inv := 255 - a
					dp[0] = uint8((uint32(sp[0])*a + bgR*inv + 127) / 255)
					dp[1] = uint8((uint32(sp[1])*a + bgG*inv + 127) / 255)
					dp[2] = uint8((uint32(sp[2])*a + bgB*inv + 127) / 255)
					dp[3] = 255
				}
				srcOff += 4
				dstOff += 4
			}
		}
		return dst

	case *image.RGBA:
		for y := 0; y < h; y++ {
			srcOff := (b.Min.Y+y-s.Rect.Min.Y)*s.Stride + (b.Min.X-s.Rect.Min.X)*4
			dstOff := y * dst.Stride
			for x := 0; x < w; x++ {
				sp := s.Pix[srcOff : srcOff+4 : srcOff+4]
				dp := dst.Pix[dstOff : dstOff+4 : dstOff+4]
				a := uint32(sp[3])
				switch a {
				case 255:
					dp[0], dp[1], dp[2], dp[3] = sp[0], sp[1], sp[2], 255
				case 0:
					dp[0], dp[1], dp[2], dp[3] = uint8(bgR), uint8(bgG), uint8(bgB), 255
				default:
					inv := 255 - a
					dp[0] = uint8(min(255, uint32(sp[0])+(bgR*inv+127)/255))
					dp[1] = uint8(min(255, uint32(sp[1])+(bgG*inv+127)/255))
					dp[2] = uint8(min(255, uint32(sp[2])+(bgB*inv+127)/255))
					dp[3] = 255
				}
				srcOff += 4
				dstOff += 4
			}
		}
		return dst

	default:
		draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.RGBA{R: bg.R, G: bg.G, B: bg.B, A: 255}}, image.Point{}, draw.Src)
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Over)
		return dst
	}
}
