package imgproc

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"os"

	"github.com/disintegration/imaging"
	"github.com/gen2brain/avif"
	"github.com/gen2brain/webp"
	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	"github.com/tdewolff/minify/v2"
	"github.com/tdewolff/minify/v2/svg"
)

// DecodeImage decodes JPG, PNG, WebP, AVIF, or rasterizes SVG into an image.Image.
// For SVGs, targetW/targetH specify the rasterization size (falling back to SVG intrinsic size or 1024px).
func DecodeImage(path string, targetW, targetH int) (image.Image, ImageFormat, error) {
	fmtKind := DetectFormatFromExt(path)
	if fmtKind == "" {
		return nil, "", ErrUnsupportedFormat
	}

	if fmtKind == FormatSVG {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", err
		}
		img, err := rasterizeSVG(data, targetW, targetH)
		return img, FormatSVG, err
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()

	switch fmtKind {
	case FormatWebP:
		img, err := webp.Decode(f)
		return img, FormatWebP, err
	case FormatAVIF:
		img, err := avif.Decode(f)
		return img, FormatAVIF, err
	default:
		img, _, err := image.Decode(f)
		return img, fmtKind, err
	}
}

func rasterizeSVG(data []byte, targetW, targetH int) (image.Image, error) {
	icon, err := oksvg.ReadIconStream(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("parse SVG: %w", err)
	}
	w, h := targetW, targetH
	if w <= 0 || h <= 0 {
		iw, ih := parseSVGDimensions(data)
		if w <= 0 && h <= 0 {
			w, h = iw, ih
		} else if w > 0 {
			h = max(1, int(math.Round(float64(w)*float64(ih)/float64(max(1, iw)))))
		} else {
			w = max(1, int(math.Round(float64(h)*float64(iw)/float64(max(1, ih)))))
		}
	}
	w = min(max(w, 1), 8192)
	h = min(max(h, 1), 8192)

	icon.SetTarget(0, 0, float64(w), float64(h))
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	scanner := rasterx.NewScannerGV(w, h, rgba, rgba.Bounds())
	dasher := rasterx.NewDasher(w, h, scanner)
	icon.Draw(dasher, 1.0)
	return rgba, nil
}

// MinifySVG compresses SVG XML markup in pure Go.
func MinifySVG(src []byte) ([]byte, error) {
	m := minify.New()
	m.AddFunc("image/svg+xml", svg.Minify)
	var out bytes.Buffer
	if err := m.Minify("image/svg+xml", &out, bytes.NewReader(src)); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// EncodeImage encodes img into JPG, PNG, WebP, or AVIF.
func EncodeImage(w io.Writer, img image.Image, format ImageFormat, quality int) error {
	if quality <= 0 {
		quality = 82
	}
	if quality > 100 {
		quality = 100
	}

	switch format {
	case FormatJPG:
		opaque := FlattenOpaque(img, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		return jpeg.Encode(w, opaque, &jpeg.Options{Quality: quality})
	case FormatPNG:
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		return enc.Encode(w, img)
	case FormatWebP:
		return webp.Encode(w, img, webp.Options{
			Quality:  quality,
			Lossless: quality >= 100,
			Method:   4,
		})
	case FormatAVIF:
		return avif.Encode(w, img, avif.Options{
			Quality:      quality,
			QualityAlpha: quality,
			Speed:        6,
			Lossless:     quality >= 100,
		})
	default:
		return ErrUnsupportedFormat
	}
}

// ApplyRotateCropResize applies rotation, horizontal flip, normalized crop, and resize in order.
func ApplyRotateCropResize(img image.Image, crop CropRect, rotateDeg int, flipH bool, resize ResizeSpec) image.Image {
	if img == nil {
		return nil
	}
	out := img

	switch ((rotateDeg % 360) + 360) % 360 {
	case 90:
		out = imaging.Rotate270(out) // imaging rotates CCW; 90 CW = Rotate270
	case 180:
		out = imaging.Rotate180(out)
	case 270:
		out = imaging.Rotate90(out)
	}
	if flipH {
		out = imaging.FlipH(out)
	}

	if !crop.IsFull() {
		c := crop.Clamp()
		b := out.Bounds()
		w, h := b.Dx(), b.Dy()
		x0 := int(math.Round(c.X * float64(w)))
		y0 := int(math.Round(c.Y * float64(h)))
		cw := max(1, int(math.Round(c.W*float64(w))))
		ch := max(1, int(math.Round(c.H*float64(h))))
		if x0+cw > w {
			cw = w - x0
		}
		if y0+ch > h {
			ch = h - y0
		}
		if cw > 0 && ch > 0 {
			rect := image.Rect(b.Min.X+x0, b.Min.Y+y0, b.Min.X+x0+cw, b.Min.Y+y0+ch)
			out = imaging.Crop(out, rect)
		}
	}

	b := out.Bounds()
	curW, curH := b.Dx(), b.Dy()
	switch resize.Mode {
	case ResizeFit:
		tw, th := resize.Width, resize.Height
		if tw > 0 && th > 0 {
			out = imaging.Fit(out, tw, th, imaging.Lanczos)
		} else if tw > 0 && curW > tw {
			out = imaging.Resize(out, tw, 0, imaging.Lanczos)
		} else if th > 0 && curH > th {
			out = imaging.Resize(out, 0, th, imaging.Lanczos)
		}
	case ResizeExact:
		tw, th := resize.Width, resize.Height
		if tw > 0 && th > 0 {
			out = imaging.Resize(out, tw, th, imaging.Lanczos)
		} else if tw > 0 {
			out = imaging.Resize(out, tw, 0, imaging.Lanczos)
		} else if th > 0 {
			out = imaging.Resize(out, 0, th, imaging.Lanczos)
		}
	case ResizePercent:
		if resize.Percent > 0 && resize.Percent != 100 {
			tw := max(1, int(math.Round(float64(curW)*resize.Percent/100.0)))
			th := max(1, int(math.Round(float64(curH)*resize.Percent/100.0)))
			out = imaging.Resize(out, tw, th, imaging.Lanczos)
		}
	}
	return out
}
