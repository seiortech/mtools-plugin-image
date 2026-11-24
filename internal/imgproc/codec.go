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
	"sync"

	"github.com/disintegration/imaging"
	"github.com/gen2brain/avif"
	"github.com/gen2brain/webp"
	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	"github.com/tdewolff/minify/v2"
	"github.com/tdewolff/minify/v2/svg"
	xwebp "golang.org/x/image/webp"
)

const (
	MaxDecodeEdge   = 16384
	MaxDecodePixels = 64_000_000
	MaxSVGFileBytes = 32 << 20
	MaxRawFileBytes = 256 << 20
	MaxResizeEdge   = 16384
	MaxResizePixels = 64_000_000
)

var svgMinifierPool = sync.Pool{
	New: func() any {
		m := minify.New()
		m.AddFunc("image/svg+xml", svg.Minify)
		return m
	},
}

func validateImageDimensions(w, h int) error {
	if w <= 0 || h <= 0 || w > MaxDecodeEdge || h > MaxDecodeEdge || int64(w)*int64(h) > MaxDecodePixels {
		return ErrImageTooLarge
	}
	return nil
}

func decodeImageConfig(r io.ReadSeeker, fmtKind ImageFormat) (image.Config, error) {
	switch fmtKind {
	case FormatWebP:
		if cfg, err := xwebp.DecodeConfig(r); err == nil {
			return cfg, nil
		}
		if _, err := r.Seek(0, io.SeekStart); err != nil {
			return image.Config{}, err
		}
		return webp.DecodeConfig(r)
	case FormatAVIF:
		return avif.DecodeConfig(r)
	default:
		cfg, _, err := image.DecodeConfig(r)
		return cfg, err
	}
}

// detachImage copies decoded pixel buffers into fresh Go-owned slices so
// WASM-backed codecs (gen2brain/webp, gen2brain/avif) never pin module memory.
func detachImage(img image.Image) image.Image {
	if img == nil {
		return nil
	}
	switch src := img.(type) {
	case *image.RGBA:
		pix := make([]byte, len(src.Pix))
		copy(pix, src.Pix)
		return &image.RGBA{Pix: pix, Stride: src.Stride, Rect: src.Rect}
	case *image.RGBA64:
		pix := make([]byte, len(src.Pix))
		copy(pix, src.Pix)
		return &image.RGBA64{Pix: pix, Stride: src.Stride, Rect: src.Rect}
	case *image.NRGBA:
		pix := make([]byte, len(src.Pix))
		copy(pix, src.Pix)
		return &image.NRGBA{Pix: pix, Stride: src.Stride, Rect: src.Rect}
	case *image.NYCbCrA:
		total := len(src.Y) + len(src.Cb) + len(src.Cr) + len(src.A)
		slab := make([]byte, total)
		off := 0
		y := slab[off : off+len(src.Y) : off+len(src.Y)]
		copy(y, src.Y)
		off += len(src.Y)
		cb := slab[off : off+len(src.Cb) : off+len(src.Cb)]
		copy(cb, src.Cb)
		off += len(src.Cb)
		cr := slab[off : off+len(src.Cr) : off+len(src.Cr)]
		copy(cr, src.Cr)
		off += len(src.Cr)
		a := slab[off : off+len(src.A) : off+len(src.A)]
		copy(a, src.A)
		return &image.NYCbCrA{
			YCbCr: image.YCbCr{
				Y:              y,
				Cb:             cb,
				Cr:             cr,
				SubsampleRatio: src.SubsampleRatio,
				YStride:        src.YStride,
				CStride:        src.CStride,
				Rect:           src.Rect,
			},
			A:       a,
			AStride: src.AStride,
		}
	default:
		return img
	}
}

func isValidSVG(data []byte) bool {
	limit := min(len(data), 4096)
	return bytes.Contains(bytes.ToLower(data[:limit]), []byte("<svg"))
}

// DecodeImage decodes JPG, PNG, WebP, AVIF, or rasterizes SVG into an image.Image.
// For SVGs, targetW/targetH specify the rasterization size (falling back to SVG intrinsic size or 512px).
func DecodeImage(path string, targetW, targetH int) (image.Image, ImageFormat, error) {
	fmtKind := DetectFormatFromExt(path)
	if fmtKind == "" {
		return nil, "", ErrUnsupportedFormat
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%w: not a regular file", ErrUnsupportedFormat)
	}

	if fmtKind == FormatSVG {
		if info.Size() > MaxSVGFileBytes {
			return nil, "", ErrImageTooLarge
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", err
		}
		if !isValidSVG(data) {
			return nil, "", fmt.Errorf("%w: invalid SVG markup", ErrUnsupportedFormat)
		}
		img, err := rasterizeSVG(data, targetW, targetH)
		return img, FormatSVG, err
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()

	cfg, err := decodeImageConfig(f, fmtKind)
	if err != nil {
		return nil, "", err
	}
	if err := validateImageDimensions(cfg.Width, cfg.Height); err != nil {
		return nil, "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, "", err
	}

	switch fmtKind {
	case FormatWebP:
		if img, err := xwebp.Decode(f); err == nil {
			return img, FormatWebP, nil
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, "", err
		}
		img, err := webp.Decode(f)
		if err != nil {
			return nil, "", err
		}
		return detachImage(img), FormatWebP, nil
	case FormatAVIF:
		img, err := avif.Decode(f)
		if err != nil {
			return nil, "", err
		}
		return detachImage(img), FormatAVIF, nil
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
	if int64(w)*int64(h) > MaxDecodePixels {
		scale := math.Sqrt(float64(MaxDecodePixels) / float64(int64(w)*int64(h)))
		w = max(1, int(float64(w)*scale))
		h = max(1, int(float64(h)*scale))
	}

	icon.SetTarget(0, 0, float64(w), float64(h))
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	scanner := rasterx.NewScannerGV(w, h, rgba, rgba.Bounds())
	dasher := rasterx.NewDasher(w, h, scanner)
	icon.Draw(dasher, 1.0)
	return rgba, nil
}

// MinifySVG compresses SVG XML markup in pure Go.
func MinifySVG(src []byte) ([]byte, error) {
	m := svgMinifierPool.Get().(*minify.M)
	defer svgMinifierPool.Put(m)
	var out bytes.Buffer
	out.Grow(len(src))
	if err := m.Minify("image/svg+xml", &out, bytes.NewReader(src)); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// EncodeImage encodes img into JPG, PNG, WebP, or AVIF.
func EncodeImage(w io.Writer, img image.Image, format ImageFormat, quality int) error {
	return EncodeImageWithOptions(w, img, format, EncodeOptions{Quality: quality})
}

// EncodeImageWithOptions encodes img into JPG, PNG, WebP, or AVIF with optional fast-preview tuning.
func EncodeImageWithOptions(w io.Writer, img image.Image, format ImageFormat, opts EncodeOptions) error {
	quality := opts.Quality
	if quality <= 0 {
		quality = 82
	}
	if quality > 100 {
		quality = 100
	}

	switch format {
	case FormatJPG:
		target := img
		if !isOpaqueImage(img) {
			target = FlattenOpaque(img, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
		return jpeg.Encode(w, target, &jpeg.Options{Quality: quality})
	case FormatPNG:
		level := png.BestCompression
		if opts.FastPreview {
			level = png.DefaultCompression
		}
		enc := png.Encoder{CompressionLevel: level}
		return enc.Encode(w, img)
	case FormatWebP:
		method := 4
		if opts.FastPreview {
			method = 1
		}
		return webp.Encode(w, img, webp.Options{
			Quality:  quality,
			Lossless: quality >= 100,
			Method:   method,
		})
	case FormatAVIF:
		speed := 6
		if opts.FastPreview {
			speed = 8
		}
		return avif.Encode(w, img, avif.Options{
			Quality:      quality,
			QualityAlpha: quality,
			Speed:        speed,
			Lossless:     quality >= 100,
		})
	default:
		return ErrUnsupportedFormat
	}
}

func clampResizeTarget(w, h int) (int, int) {
	if w <= 0 && h <= 0 {
		return w, h
	}
	if w > MaxResizeEdge {
		if h > 0 {
			h = max(1, int(math.Round(float64(h)*float64(MaxResizeEdge)/float64(w))))
		}
		w = MaxResizeEdge
	}
	if h > MaxResizeEdge {
		if w > 0 {
			w = max(1, int(math.Round(float64(w)*float64(MaxResizeEdge)/float64(h))))
		}
		h = MaxResizeEdge
	}
	if w > 0 && h > 0 && int64(w)*int64(h) > MaxResizePixels {
		scale := math.Sqrt(float64(MaxResizePixels) / float64(int64(w)*int64(h)))
		w = max(1, int(float64(w)*scale))
		h = max(1, int(float64(h)*scale))
	}
	return w, h
}

// ComputeOutputDimensions calculates the final pixel dimensions after orientation,
// rotation, normalized crop, and resize spec, clamped to safe bounds.
func ComputeOutputDimensions(origW, origH, orientation, rotateDeg int, autoOrient bool, crop CropRect, resize ResizeSpec) (int, int) {
	w := max(origW, 1)
	h := max(origH, 1)
	if autoOrient && orientation >= 5 && orientation <= 8 {
		w, h = h, w
	}
	rot := ((rotateDeg % 360) + 360) % 360
	if rot == 90 || rot == 270 {
		w, h = h, w
	}

	if !crop.IsFull() {
		c := crop.Clamp()
		x0 := int(math.Round(c.X * float64(w)))
		y0 := int(math.Round(c.Y * float64(h)))
		cw := max(1, int(math.Round(c.W*float64(w))))
		ch := max(1, int(math.Round(c.H*float64(h))))
		if x0+cw > w {
			cw = max(1, w-x0)
		}
		if y0+ch > h {
			ch = max(1, h-y0)
		}
		w, h = cw, ch
	}

	switch resize.Mode {
	case ResizeFit:
		tw, th := clampResizeTarget(resize.Width, resize.Height)
		if tw > 0 && th > 0 {
			if w > tw || h > th {
				scale := min(float64(tw)/float64(w), float64(th)/float64(h))
				w = max(1, int(math.Round(float64(w)*scale)))
				h = max(1, int(math.Round(float64(h)*scale)))
			}
		} else if tw > 0 && w > tw {
			h = max(1, int(math.Round(float64(h)*float64(tw)/float64(w))))
			w = tw
		} else if th > 0 && h > th {
			w = max(1, int(math.Round(float64(w)*float64(th)/float64(h))))
			h = th
		}
	case ResizeExact:
		tw, th := clampResizeTarget(resize.Width, resize.Height)
		if tw > 0 && th > 0 {
			w, h = tw, th
		} else if tw > 0 {
			h = max(1, int(math.Round(float64(h)*float64(tw)/float64(w))))
			w = tw
		} else if th > 0 {
			w = max(1, int(math.Round(float64(w)*float64(th)/float64(h))))
			h = th
		}
	case ResizePercent:
		if resize.Percent > 0 && resize.Percent != 100 {
			nw := max(1, int(math.Round(float64(w)*resize.Percent/100.0)))
			nh := max(1, int(math.Round(float64(h)*resize.Percent/100.0)))
			w, h = clampResizeTarget(nw, nh)
		}
	}
	return clampResizeTarget(w, h)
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
		tw, th := clampResizeTarget(resize.Width, resize.Height)
		if tw > 0 && th > 0 {
			out = imaging.Fit(out, tw, th, imaging.Lanczos)
		} else if tw > 0 && curW > tw {
			out = imaging.Resize(out, tw, 0, imaging.Lanczos)
		} else if th > 0 && curH > th {
			out = imaging.Resize(out, 0, th, imaging.Lanczos)
		}
	case ResizeExact:
		tw, th := clampResizeTarget(resize.Width, resize.Height)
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
			tw, th = clampResizeTarget(tw, th)
			out = imaging.Resize(out, tw, th, imaging.Lanczos)
		}
	}
	return out
}
