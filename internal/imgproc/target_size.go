package imgproc

import (
	"bytes"
	"context"
	"image"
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if initialQuality <= 0 {
		initialQuality = 82
	}
	if initialQuality > 100 {
		initialQuality = 100
	}

	encodeBuf := func(src image.Image, q int) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if err := EncodeImage(&buf, src, format, q); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}

	first, err := encodeBuf(img, initialQuality)
	if err != nil || maxBytes <= 0 || int64(len(first)) <= maxBytes {
		return first, err
	}

	// Binary search quality for lossy formats.
	bestUnder := []byte(nil)
	if format != FormatPNG {
		lo, hi := 10, initialQuality-1
		for lo <= hi {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			mid := (lo + hi) / 2
			cand, err := encodeBuf(img, mid)
			if err != nil {
				return nil, err
			}
			if int64(len(cand)) <= maxBytes {
				bestUnder = cand
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		if bestUnder != nil {
			return bestUnder, nil
		}
	}

	if !autoDownscale {
		return nil, ErrTargetUnreachable
	}

	// Progressive 0.85x downscale fallback until encoded bytes <= maxBytes.
	cur := img
	q := 10
	if format == FormatPNG {
		q = initialQuality
	}
	for step := 0; step < 10; step++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := cur.Bounds()
		nw := int(math.Round(float64(b.Dx()) * 0.85))
		nh := int(math.Round(float64(b.Dy()) * 0.85))
		if nw < 32 || nh < 32 {
			break
		}
		cur = imaging.Resize(cur, nw, nh, imaging.Lanczos)
		cand, err := encodeBuf(cur, q)
		if err != nil {
			return nil, err
		}
		if int64(len(cand)) <= maxBytes {
			// If lossy, try refining quality back up at this resolution.
			if format != FormatPNG {
				lo, hi := q, initialQuality
				best := cand
				for lo <= hi {
					mid := (lo + hi) / 2
					c2, err := encodeBuf(cur, mid)
					if err != nil {
						return nil, err
					}
					if int64(len(c2)) <= maxBytes {
						best = c2
						lo = mid + 1
					} else {
						hi = mid - 1
					}
				}
				return best, nil
			}
			return cand, nil
		}
	}
	return nil, ErrTargetUnreachable
}
