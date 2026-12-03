package imgproc

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"math"

	"github.com/disintegration/imaging"
)

func imageToNRGBACopy(src image.Image) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 {
		return dst
	}
	if n, ok := src.(*image.NRGBA); ok {
		if n.Stride == dst.Stride && b.Min == n.Rect.Min && b.Max == n.Rect.Max {
			copy(dst.Pix, n.Pix)
			return dst
		}
		rowBytes := w * 4
		for y := 0; y < h; y++ {
			srcOff := (b.Min.Y+y-n.Rect.Min.Y)*n.Stride + (b.Min.X-n.Rect.Min.X)*4
			dstOff := y * dst.Stride
			copy(dst.Pix[dstOff:dstOff+rowBytes], n.Pix[srcOff:srcOff+rowBytes])
		}
		return dst
	}
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

type floodSpan struct {
	y, x0, x1 int32
}

// RemoveBackgroundPureGo removes solid, studio, chroma-key, or white paper
// backgrounds without external models or network access.
func RemoveBackgroundPureGo(ctx context.Context, src image.Image, spec BGRemoveSpec) (*image.NRGBA, error) {
	if src == nil {
		return nil, ErrEmptyInput
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1)), nil
	}

	tol := spec.Tolerance
	if tol <= 0 {
		tol = 24
	}
	if tol > 100 {
		tol = 100
	}
	// Map 1..100 tolerance to Euclidean RGB distance (max ~441.67).
	maxDist := float64(tol) * 2.2
	feather := float64(max(0, spec.Feather)) * 2.5

	dst := imageToNRGBACopy(src)

	switch spec.Mode {
	case BGRemovePaperLuminance:
		thresh := 1.0 - float64(tol)/140.0
		if thresh < 0.35 {
			thresh = 0.35
		}
		if thresh > 0.96 {
			thresh = 0.96
		}
		var alphaLUT [1025]uint8
		for i := 0; i <= 1024; i++ {
			lum := float64(i) / 1024.0
			if lum >= thresh {
				alphaLUT[i] = 0
				continue
			}
			a := math.Pow((thresh-lum)/thresh, 0.7)
			if a > 1 {
				a = 1
			}
			alphaLUT[i] = uint8(math.Round(a * 255.0))
		}
		for y := 0; y < h; y++ {
			if y&63 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			rowOff := y * dst.Stride
			for x := 0; x < w; x++ {
				off := rowOff + x*4
				a := dst.Pix[off+3]
				if a == 0 {
					continue
				}
				r, g, bl := int(dst.Pix[off]), int(dst.Pix[off+1]), int(dst.Pix[off+2])
				lumIdx := (306*r + 601*g + 117*bl) >> 8
				if lumIdx > 1024 {
					lumIdx = 1024
				}
				scale := alphaLUT[lumIdx]
				if scale == 0 {
					dst.Pix[off] = 0
					dst.Pix[off+1] = 0
					dst.Pix[off+2] = 0
					dst.Pix[off+3] = 0
				} else {
					dst.Pix[off+3] = uint8((uint16(a)*uint16(scale) + 127) / 255)
				}
			}
		}
		return dst, nil

	case BGRemoveColorKey:
		kr, kg, kb := int32(spec.KeyR), int32(spec.KeyG), int32(spec.KeyB)
		maxDistSq := int32(maxDist * maxDist)
		totalFeather := maxDist + feather
		maxFeatherSq := int32(math.Ceil(totalFeather * totalFeather))
		for y := 0; y < h; y++ {
			if y&63 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			rowOff := y * dst.Stride
			for x := 0; x < w; x++ {
				off := rowOff + x*4
				a := dst.Pix[off+3]
				if a == 0 {
					continue
				}
				dr := int32(dst.Pix[off]) - kr
				dg := int32(dst.Pix[off+1]) - kg
				db := int32(dst.Pix[off+2]) - kb
				d2 := dr*dr + dg*dg + db*db
				if d2 <= maxDistSq {
					dst.Pix[off+3] = 0
				} else if feather > 0 && d2 < maxFeatherSq {
					d := math.Sqrt(float64(d2))
					ratio := (d - maxDist) / feather
					dst.Pix[off+3] = uint8(math.Round(float64(a) * ratio))
				}
			}
		}
		return dst, nil

	default: // BGRemoveCornerFlood (scanline flood fill)
		corners := [4][2]int{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}}
		var sumR, sumG, sumB int
		for _, pt := range corners {
			off := pt[1]*dst.Stride + pt[0]*4
			sumR += int(dst.Pix[off])
			sumG += int(dst.Pix[off+1])
			sumB += int(dst.Pix[off+2])
		}
		bgR := int32((sumR + 2) / 4)
		bgG := int32((sumG + 2) / 4)
		bgB := int32((sumB + 2) / 4)

		maxDistSq := int32(maxDist * maxDist)
		totalFeather := maxDist + feather
		maxFeatherSq := int32(math.Ceil(totalFeather * totalFeather))

		state := make([]uint8, w*h)
		isBG := func(x, y int) bool {
			off := y*dst.Stride + x*4
			if dst.Pix[off+3] == 0 {
				return true
			}
			dr := int32(dst.Pix[off]) - bgR
			dg := int32(dst.Pix[off+1]) - bgG
			db := int32(dst.Pix[off+2]) - bgB
			return dr*dr+dg*dg+db*db <= maxDistSq
		}

		stack := make([]floodSpan, 0, 256)
		pushRowRuns := func(y, x0, x1 int) {
			if y < 0 || y >= h {
				return
			}
			rowIdx := y * w
			x := x0
			for x <= x1 {
				if state[rowIdx+x] != 0 || !isBG(x, y) {
					x++
					continue
				}
				rx0 := x
				for rx0 > 0 && state[rowIdx+rx0-1] == 0 && isBG(rx0-1, y) {
					rx0--
				}
				rx1 := x
				for rx1+1 < w && state[rowIdx+rx1+1] == 0 && isBG(rx1+1, y) {
					rx1++
				}
				for kx := rx0; kx <= rx1; kx++ {
					state[rowIdx+kx] = 1
				}
				stack = append(stack, floodSpan{y: int32(y), x0: int32(rx0), x1: int32(rx1)})
				x = rx1 + 1
			}
		}

		// Seed from all 4 borders.
		pushRowRuns(0, 0, w-1)
		if h > 1 {
			pushRowRuns(h-1, 0, w-1)
		}
		for y := 1; y < h-1; y++ {
			if state[y*w] == 0 && isBG(0, y) {
				pushRowRuns(y, 0, 0)
			}
			if w > 1 && state[y*w+w-1] == 0 && isBG(w-1, y) {
				pushRowRuns(y, w-1, w-1)
			}
		}

		iters := 0
		for len(stack) > 0 {
			if iters&1023 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			iters++
			sp := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			y := int(sp.y)
			x0 := int(sp.x0)
			x1 := int(sp.x1)
			pushRowRuns(y-1, x0, x1)
			pushRowRuns(y+1, x0, x1)
		}

		for y := 0; y < h; y++ {
			if y&63 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			rowIdx := y * w
			rowOff := y * dst.Stride
			for x := 0; x < w; x++ {
				off := rowOff + x*4
				if state[rowIdx+x] != 0 {
					dst.Pix[off] = 0
					dst.Pix[off+1] = 0
					dst.Pix[off+2] = 0
					dst.Pix[off+3] = 0
					continue
				}
				if feather > 0 && touchesStateBG(state, w, h, x, y) {
					dr := int32(dst.Pix[off]) - bgR
					dg := int32(dst.Pix[off+1]) - bgG
					db := int32(dst.Pix[off+2]) - bgB
					d2 := dr*dr + dg*dg + db*db
					if d2 < maxFeatherSq {
						d := math.Sqrt(float64(d2))
						ratio := max(0, (d-maxDist)/feather)
						dst.Pix[off+3] = uint8(math.Round(float64(dst.Pix[off+3]) * ratio))
					}
				}
			}
		}
		return dst, nil
	}
}

// CompositeBackground places a transparent image onto a solid backdrop when requested.
func CompositeBackground(src *image.NRGBA, bgFill string) image.Image {
	switch bgFill {
	case "white":
		return FlattenOpaque(src, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	case "sage":
		return FlattenOpaque(src, color.RGBA{R: 220, G: 230, B: 213, A: 255})
	default:
		return src
	}
}

// CompositeBackgroundWithSpec composites a transparent foreground onto solid, gradient, or image backdrops.
func CompositeBackgroundWithSpec(ctx context.Context, fg *image.NRGBA, spec BGRemoveSpec) (image.Image, error) {
	if fg == nil {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch spec.BgFill {
	case "", "transparent":
		return fg, nil
	case "white", "sage":
		return CompositeBackground(fg, spec.BgFill), nil
	case "solid":
		col, err := ParseHexColor(spec.BgColorHex)
		if err != nil {
			if spec.BgColorHex == "" {
				col = color.RGBA{R: 255, G: 255, B: 255, A: 255}
			} else {
				return nil, err
			}
		}
		col.A = 255
		return FlattenOpaque(fg, col), nil
	case "gradient":
		c1 := color.RGBA{R: 220, G: 230, B: 213, A: 255}
		if spec.BgColorHex != "" {
			parsed, err := ParseHexColor(spec.BgColorHex)
			if err != nil {
				return nil, err
			}
			c1 = parsed
		}
		c2 := color.RGBA{R: 74, G: 93, B: 69, A: 255}
		if spec.BgGradHex2 != "" {
			parsed, err := ParseHexColor(spec.BgGradHex2)
			if err != nil {
				return nil, err
			}
			c2 = parsed
		}
		return compositeLinearGradient(ctx, fg, c1, c2, spec.BgGradAngle)
	case "image":
		if spec.BgImagePath == "" {
			return fg, nil
		}
		return compositeBackdropImage(ctx, fg, spec.BgImagePath, spec.BgImageBlur)
	default:
		return fg, nil
	}
}

func compositeLinearGradient(ctx context.Context, fg *image.NRGBA, c1, c2 color.RGBA, angleDeg int) (*image.NRGBA, error) {
	b := fg.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	rad := float64(angleDeg) * math.Pi / 180.0
	dx := math.Cos(rad)
	dy := math.Sin(rad)

	// Project 4 corners to find min/max along gradient axis.
	minP, maxP := math.Inf(1), math.Inf(-1)
	for _, pt := range [4][2]float64{{0, 0}, {float64(w), 0}, {0, float64(h)}, {float64(w), float64(h)}} {
		p := pt[0]*dx + pt[1]*dy
		if p < minP {
			minP = p
		}
		if p > maxP {
			maxP = p
		}
	}
	span := max(maxP-minP, 1e-6)

	for y := 0; y < h; y++ {
		if y&63 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		srcRow := y * fg.Stride
		dstRow := y * dst.Stride
		for x := 0; x < w; x++ {
			t := (float64(x)*dx + float64(y)*dy - minP) / span
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			bgR := float64(c1.R)*(1-t) + float64(c2.R)*t
			bgG := float64(c1.G)*(1-t) + float64(c2.G)*t
			bgB := float64(c1.B)*(1-t) + float64(c2.B)*t

			so := srcRow + x*4
			do := dstRow + x*4
			a := float64(fg.Pix[so+3]) / 255.0
			invA := 1.0 - a
			dst.Pix[do] = uint8(math.Round(float64(fg.Pix[so])*a + bgR*invA))
			dst.Pix[do+1] = uint8(math.Round(float64(fg.Pix[so+1])*a + bgG*invA))
			dst.Pix[do+2] = uint8(math.Round(float64(fg.Pix[so+2])*a + bgB*invA))
			dst.Pix[do+3] = 255
		}
	}
	return dst, nil
}

func compositeBackdropImage(ctx context.Context, fg *image.NRGBA, bgPath string, blurSigma float64) (*image.NRGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b := fg.Bounds()
	w, h := b.Dx(), b.Dy()
	bgImg, _, err := DecodeImage(bgPath, w, h)
	if err != nil {
		return nil, err
	}
	filled := imaging.Fill(bgImg, w, h, imaging.Center, imaging.Linear)
	if blurSigma > 0 {
		if blurSigma > 40 {
			blurSigma = 40
		}
		filled = imaging.Blur(filled, blurSigma)
	}
	dst := imageToNRGBACopy(filled)
	compositeLayerOver(dst, fg, 0, 0, 1.0)
	return dst, nil
}

func touchesStateBG(state []uint8, w, h, x, y int) bool {
	y0 := max(0, y-1)
	y1 := min(h-1, y+1)
	x0 := max(0, x-1)
	x1 := min(w-1, x+1)
	for ny := y0; ny <= y1; ny++ {
		row := ny * w
		for nx := x0; nx <= x1; nx++ {
			if state[row+nx] != 0 {
				return true
			}
		}
	}
	return false
}
