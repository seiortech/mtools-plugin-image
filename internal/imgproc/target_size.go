package imgproc

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"math"

	"github.com/disintegration/imaging"
)

// EncodeWithinTargetBytes encodes img to format. When maxBytes > 0, it binary-searches
// quality [10..initialQuality] and, if autoDownscale is enabled, steps dimensions by 0.85x
// until the encoded payload fits within maxBytes.
func EncodeWithinTargetBytes(
	ctx context.Context,
	img image.Image,
	format ImageFormat,
	initialQuality int,
	maxBytes int64,
	autoDownscale bool,
) ([]byte, error) {
	return EncodeWithinTargetBytesWithOptions(ctx, img, format, EncodeOptions{Quality: initialQuality}, maxBytes, autoDownscale)
}

// EncodeWithinTargetBytesWithOptions is the fast-preview-capable variant of EncodeWithinTargetBytes.
func EncodeWithinTargetBytesWithOptions(
	ctx context.Context,
	img image.Image,
	format ImageFormat,
	opts EncodeOptions,
	maxBytes int64,
	autoDownscale bool,
) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	initialQuality := opts.Quality
	if initialQuality <= 0 {
		initialQuality = 82
	}
	if initialQuality > 100 {
		initialQuality = 100
	}

	srcImg := img
	if format == FormatJPG && !isOpaqueImage(srcImg) {
		srcImg = FlattenOpaque(srcImg, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	}

	var buf bytes.Buffer
	encodeBuf := func(src image.Image, q int) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		buf.Reset()
		if err := EncodeImageWithOptions(&buf, src, format, EncodeOptions{
			Quality:     q,
			FastPreview: opts.FastPreview,
		}); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}

	first, err := encodeBuf(srcImg, initialQuality)
	if err != nil || maxBytes <= 0 || int64(len(first)) <= maxBytes {
		if err != nil {
			return nil, err
		}
		return append([]byte(nil), first...), nil
	}

	// Binary search quality for lossy formats.
	var bestUnder []byte
	if format != FormatPNG {
		lo, hi := 10, initialQuality-1
		for lo <= hi {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			mid := (lo + hi) / 2
			cand, err := encodeBuf(srcImg, mid)
			if err != nil {
				return nil, err
			}
			if int64(len(cand)) <= maxBytes {
				bestUnder = append(bestUnder[:0], cand...)
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		if len(bestUnder) > 0 {
			return bestUnder, nil
		}
	}

	if !autoDownscale {
		return nil, ErrTargetUnreachable
	}

	// Progressive 0.85^(step+1) downscale directly from srcImg until encoded bytes <= maxBytes.
	origBounds := srcImg.Bounds()
	origW, origH := origBounds.Dx(), origBounds.Dy()
	filter := imaging.Lanczos
	if opts.FastPreview {
		filter = imaging.Linear
	}

	q := 10
	if format == FormatPNG {
		q = initialQuality
	}
	for step := 0; step < 10; step++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		scale := math.Pow(0.85, float64(step+1))
		nw := int(math.Round(float64(origW) * scale))
		nh := int(math.Round(float64(origH) * scale))
		if nw < 32 || nh < 32 {
			break
		}
		cur := imaging.Resize(srcImg, nw, nh, filter)
		cand, err := encodeBuf(cur, q)
		if err != nil {
			return nil, err
		}
		if int64(len(cand)) <= maxBytes {
			best := append([]byte(nil), cand...)
			// If lossy, refine quality back up at this resolution (q was already tested).
			if format != FormatPNG {
				lo, hi := q+1, initialQuality
				for lo <= hi {
					mid := (lo + hi) / 2
					c2, err := encodeBuf(cur, mid)
					if err != nil {
						return nil, err
					}
					if int64(len(c2)) <= maxBytes {
						best = append(best[:0], c2...)
						lo = mid + 1
					} else {
						hi = mid - 1
					}
				}
			}
			return best, nil
		}
	}
	return nil, ErrTargetUnreachable
}
