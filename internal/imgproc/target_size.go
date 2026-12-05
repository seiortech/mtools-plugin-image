package imgproc

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"math"

	"github.com/disintegration/imaging"
	"github.com/seiortech/mtools-sdk/pluginapi"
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
	preFlattened := false
	if format == FormatJPG && !isOpaqueImage(srcImg) {
		srcImg = FlattenOpaque(srcImg, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		preFlattened = true
	} else if format == FormatJPG {
		preFlattened = true
	}

	var buf bytes.Buffer
	encodeBuf := func(src image.Image, q int) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		buf.Reset()
		if err := EncodeImageWithOptions(&buf, src, format, EncodeOptions{
			Quality:         q,
			FastPreview:     opts.FastPreview,
			SkipOpaqueCheck: preFlattened,
			ForTargetSearch: true,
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
	minQ := min(10, initialQuality)
	if format != FormatPNG && format != FormatGIF && format != FormatBMP && format != FormatTIFF && format != FormatICO {
		lo, hi := minQ, initialQuality-1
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
			pluginapi.LoggerFromContext(ctx).Debug("target size reached via quality search", "component", "target_size", "format", string(format), "bytes", len(bestUnder))
			return bestUnder, nil
		}
	}

	if !autoDownscale {
		pluginapi.LoggerFromContext(ctx).Warn("target size unreachable without downscale", "component", "target_size", "format", string(format), "max_bytes", maxBytes)
		return nil, ErrTargetUnreachable
	}

	// Progressive 0.85^(step+1) downscale directly from srcImg until encoded bytes <= maxBytes.
	origBounds := srcImg.Bounds()
	origW, origH := origBounds.Dx(), origBounds.Dy()
	filter := imaging.Lanczos
	if opts.FastPreview {
		filter = imaging.Linear
	}

	q := minQ
	if format == FormatPNG || format == FormatGIF || format == FormatBMP || format == FormatTIFF || format == FormatICO {
		q = initialQuality
	}
	prevW, prevH := origW, origH
	for step := 0; step < 16; step++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		scale := math.Pow(0.85, float64(step+1))
		nw := max(1, int(math.Round(float64(origW)*scale)))
		nh := max(1, int(math.Round(float64(origH)*scale)))
		if nw == prevW && nh == prevH {
			if nw <= 1 && nh <= 1 {
				break
			}
			nw = max(1, nw-1)
			nh = max(1, nh-1)
		}
		prevW, prevH = nw, nh
		cur := imaging.Resize(srcImg, nw, nh, filter)
		cand, err := encodeBuf(cur, q)
		if err != nil {
			return nil, err
		}
		if int64(len(cand)) <= maxBytes {
			best := append([]byte(nil), cand...)
			if format != FormatPNG && format != FormatGIF && format != FormatBMP && format != FormatTIFF && format != FormatICO {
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
			pluginapi.LoggerFromContext(ctx).Debug("target size reached via downscale", "component", "target_size", "format", string(format), "step", step+1, "w", nw, "h", nh, "bytes", len(best))
			return best, nil
		}
		if nw <= 1 && nh <= 1 {
			break
		}
	}
	pluginapi.LoggerFromContext(ctx).Warn("target size unreachable after downscale", "component", "target_size", "format", string(format), "max_bytes", maxBytes)
	return nil, ErrTargetUnreachable
}
