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
	pngMagic        = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	svgCommentRe    = regexp.MustCompile(`(?s)<!--.*?-->`)
	svgMetadataRe   = regexp.MustCompile(`(?is)<(?:[a-z0-9_-]+:)?metadata\b[^>]*>.*?</(?:[a-z0-9_-]+:)?metadata>|<metadata\b[^>]*/\s*>`)
	svgRDFRe        = regexp.MustCompile(`(?is)<rdf:RDF\b[^>]*>.*?</rdf:RDF>`)
	svgSodipodiRe   = regexp.MustCompile(`(?is)<sodipodi:namedview\b[^>]*>.*?</sodipodi:namedview>|<sodipodi:namedview\b[^>]*/\s*>`)
	svgTitleDescRe  = regexp.MustCompile(`(?is)<(?:title|desc)\b[^>]*>.*?</(?:title|desc)>`)
	svgInkscapePath = regexp.MustCompile(`(?i)\s+inkscape:export-filename\s*=\s*(?:"[^"]*"|'[^']*')`)
	svgCDataRe      = regexp.MustCompile(`(?s)<!\[CDATA\[.*?\]\]>`)
	iccPrefix       = []byte("ICC_PROFILE\x00")
	adobePrefix     = []byte("Adobe")
	jfifPrefix      = []byte("JFIF\x00")
	jfxxPrefix      = []byte("JFXX\x00")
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
		if !isValidSVG(src) {
			return nil, errors.New("not a valid SVG document")
		}
		return stripSVG(src), nil
	default:
		return nil, ErrUnsupportedFormat
	}
}

func stripSVG(src []byte) []byte {
	// Protect CDATA blocks from regex stripping.
	var cdatas [][]byte
	masked := svgCDataRe.ReplaceAllFunc(src, func(b []byte) []byte {
		idx := len(cdatas)
		cp := make([]byte, len(b))
		copy(cp, b)
		cdatas = append(cdatas, cp)
		return []byte("\x00MTOOLS_CDATA_" + string(rune('A'+idx%26)) + "_" + itoaSimple(idx) + "\x00")
	})
	out := svgMetadataRe.ReplaceAll(masked, nil)
	out = svgRDFRe.ReplaceAll(out, nil)
	out = svgSodipodiRe.ReplaceAll(out, nil)
	out = svgTitleDescRe.ReplaceAll(out, nil)
	out = svgInkscapePath.ReplaceAll(out, nil)
	out = svgCommentRe.ReplaceAll(out, nil)
	for i, b := range cdatas {
		tok := []byte("\x00MTOOLS_CDATA_" + string(rune('A'+i%26)) + "_" + itoaSimple(i) + "\x00")
		out = bytes.Replace(out, tok, b, 1)
	}
	return out
}

func itoaSimple(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func stripJPEG(src []byte, preserveICC bool) ([]byte, error) {
	if len(src) < 4 || src[0] != 0xff || src[1] != 0xd8 {
		return nil, errors.New("not a valid JPEG stream")
	}
	var out bytes.Buffer
	out.Grow(len(src))
	out.Write([]byte{0xff, 0xd8})

	i := 2
	sawSOS := false
	sawEOI := false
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
		// EOI: stop here so post-EOI trailers (Motion Photos / XMP / thumbnails) are stripped.
		if marker == 0xd9 {
			out.Write([]byte{0xff, 0xd9})
			sawEOI = true
			break
		}
		if i+2 > len(src) {
			return nil, errors.New("truncated JPEG segment")
		}
		segLen := int(binary.BigEndian.Uint16(src[i : i+2]))
		if segLen < 2 || i+segLen > len(src) {
			return nil, errors.New("invalid JPEG segment length")
		}

		// SOS: copy scan header and entropy-coded scan data, then resume marker scanning
		// so progressive multi-scan JPEGs strip inter-scan APPn/COM and post-EOI trailers.
		if marker == 0xda {
			sawSOS = true
			out.WriteByte(0xff)
			out.WriteByte(marker)
			out.Write(src[i : i+segLen])
			i += segLen
			scanStart := i
			for i < len(src) {
				if src[i] != 0xff {
					i++
					continue
				}
				if i+1 >= len(src) {
					i++
					break
				}
				next := src[i+1]
				if next == 0x00 || (next >= 0xd0 && next <= 0xd7) {
					i += 2
					continue
				}
				if next == 0xff {
					i++
					continue
				}
				break
			}
			out.Write(src[scanStart:i])
			continue
		}

		drop := false
		switch {
		case marker == 0xe0: // APP0: drop JFXX thumbnails; strip JFIF embedded thumbnails if present
			payload := src[i+2 : i+segLen]
			if bytes.HasPrefix(payload, jfxxPrefix) {
				drop = true
			} else if bytes.HasPrefix(payload, jfifPrefix) && len(payload) > 14 {
				// JFIF\0 (5) + ver (2) + units (1) + xdens (2) + ydens (2) + xthumb (1) + ythumb (1) = 14
				if payload[12] != 0 || payload[13] != 0 {
					var jfifHdr [16]byte
					binary.BigEndian.PutUint16(jfifHdr[0:2], 16)
					copy(jfifHdr[2:14], payload[:12])
					jfifHdr[14] = 0
					jfifHdr[15] = 0
					out.WriteByte(0xff)
					out.WriteByte(0xe0)
					out.Write(jfifHdr[:])
					drop = true
				}
			}
		case marker == 0xe1: // APP1: EXIF / XMP
			drop = true
		case marker == 0xe2: // APP2: keep only ICC_PROFILE\0 when preserveICC is true (strip MPF/FlashPix)
			payload := src[i+2 : i+segLen]
			if !preserveICC || !bytes.HasPrefix(payload, iccPrefix) {
				drop = true
			}
		case marker == 0xee: // APP14: preserve Adobe ColorTransform (needed for CMYK/YCCK/RGB JPEGs)
			payload := src[i+2 : i+segLen]
			if !bytes.HasPrefix(payload, adobePrefix) {
				drop = true
			}
		case marker >= 0xe3 && marker <= 0xef: // APP3..APP15 (IPTC, etc.)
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
	if !sawSOS || !sawEOI {
		return nil, errors.New("truncated JPEG stream (missing SOS/EOI)")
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
	sawIEND := false
	for i+12 <= len(src) {
		chunkLen := uint64(binary.BigEndian.Uint32(src[i : i+4]))
		chunkType := string(src[i+4 : i+8])
		if chunkLen > uint64(len(src)-i-12) {
			return nil, errors.New("corrupt PNG chunk")
		}
		total := 12 + int(chunkLen)
		drop := false
		switch chunkType {
		case "eXIf", "tEXt", "iTXt", "zTXt", "tIME", "dSIG", "prVW":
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
			sawIEND = true
			break
		}
	}
	if !sawIEND {
		return nil, errors.New("truncated PNG stream (missing IEND)")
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
	chunksWritten := 0
	for i+8 <= len(src) {
		fourCC := string(src[i : i+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(src[i+4 : i+8]))
		avail := uint64(len(src) - i - 8)
		padded := chunkSize + (chunkSize & 1)
		readSize := padded
		if padded > avail {
			// Accept odd-length final chunk missing trailing pad byte at EOF.
			if chunkSize <= avail {
				readSize = chunkSize
			} else {
				return nil, errors.New("corrupt WebP chunk")
			}
		}
		total := 8 + int(readSize)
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
			chunksWritten++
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
			if readSize < padded {
				out.WriteByte(0)
			}
		}
		i += total
	}
	if chunksWritten == 0 {
		return nil, errors.New("empty WebP RIFF stream")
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
