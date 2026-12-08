package imgproc

import (
	"context"
	"image"
	"math"

	"github.com/disintegration/imaging"
)

// ApplyAdjustments applies global color/tone presets and sliders onto a copy of img.
func ApplyAdjustments(ctx context.Context, img *image.NRGBA, adj AdjustmentsSpec) (*image.NRGBA, error) {
	if img == nil {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if adj.IsIdentity() {
		return img, nil
	}
	out := imageToNRGBACopy(img)

	switch adj.Preset {
	case "auto":
		out = autoStretchHistogram(out)
	case "grayscale":
		out = imaging.Grayscale(out)
	case "sepia":
		applySepia(out)
	case "invert":
		out = imaging.Invert(out)
	case "doc_scan":
		applyDocumentScan(out)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if adj.Brightness != 0 {
		out = imaging.AdjustBrightness(out, clampFloatRange(adj.Brightness, -100, 100))
	}
	if adj.Contrast != 0 {
		out = imaging.AdjustContrast(out, clampFloatRange(adj.Contrast, -100, 100))
	}
	if adj.Saturation != 0 {
		out = imaging.AdjustSaturation(out, clampFloatRange(adj.Saturation, -100, 100))
	}
	if adj.Exposure != 0 {
		gamma := math.Pow(2.0, clampFloatRange(adj.Exposure, -100, 100)/100.0)
		out = imaging.AdjustGamma(out, gamma)
	}
	if adj.Sharpen > 0 {
		sigma := 0.3 + (clampFloatRange(adj.Sharpen, 0, 100)/100.0)*2.2
		out = imaging.Sharpen(out, sigma)
	}
	return out, nil
}

func clampFloatRange(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func autoStretchHistogram(img *image.NRGBA) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	var hist [256]int
	total := 0
	for y := 0; y < h; y++ {
		row := y * img.Stride
		for x := 0; x < w; x++ {
			o := row + x*4
			if img.Pix[o+3] == 0 {
				continue
			}
			lum := (306*int(img.Pix[o]) + 601*int(img.Pix[o+1]) + 117*int(img.Pix[o+2])) >> 10
			if lum > 255 {
				lum = 255
			}
			hist[lum]++
			total++
		}
	}
	if total == 0 {
		return img
	}
	lowCut := total * 2 / 100
	highCut := total * 98 / 100
	acc, lo, hi := 0, 0, 255
	for i := 0; i < 256; i++ {
		acc += hist[i]
		if acc >= lowCut {
			lo = i
			break
		}
	}
	acc = 0
	for i := 0; i < 256; i++ {
		acc += hist[i]
		if acc >= highCut {
			hi = i
			break
		}
	}
	if hi <= lo+4 {
		return img
	}
	scale := 255.0 / float64(hi-lo)
	for y := 0; y < h; y++ {
		row := y * img.Stride
		for x := 0; x < w; x++ {
			o := row + x*4
			for c := 0; c < 3; c++ {
				v := float64(int(img.Pix[o+c])-lo) * scale
				img.Pix[o+c] = uint8(clampFloat255(v))
			}
		}
	}
	return img
}

func applySepia(img *image.NRGBA) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		row := y * img.Stride
		for x := 0; x < w; x++ {
			o := row + x*4
			r, g, bl := float64(img.Pix[o]), float64(img.Pix[o+1]), float64(img.Pix[o+2])
			img.Pix[o] = uint8(clampFloat255(0.393*r + 0.769*g + 0.189*bl))
			img.Pix[o+1] = uint8(clampFloat255(0.349*r + 0.686*g + 0.168*bl))
			img.Pix[o+2] = uint8(clampFloat255(0.272*r + 0.534*g + 0.131*bl))
		}
	}
}

func applyDocumentScan(img *image.NRGBA) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		row := y * img.Stride
		for x := 0; x < w; x++ {
			o := row + x*4
			lum := (306*int(img.Pix[o]) + 601*int(img.Pix[o+1]) + 117*int(img.Pix[o+2])) >> 10
			// High-contrast S-curve lifting paper to crisp white and ink to deep charcoal.
			norm := float64(lum) / 255.0
			if norm > 0.72 {
				norm = 1.0
			} else if norm < 0.25 {
				norm *= 0.4
			} else {
				norm = (norm - 0.25) / 0.47
			}
			v := uint8(clampFloat255(norm * 255.0))
			img.Pix[o] = v
			img.Pix[o+1] = v
			img.Pix[o+2] = v
		}
	}
}
