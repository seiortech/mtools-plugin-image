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
		return nil, ErrInvalidDimensions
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
	featherPx := min(max(0, spec.Feather), 64)
	feather := float64(featherPx) * 2.5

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
		var alphaLUT [1021]uint8
		for i := 0; i <= 1020; i++ {
			lum := float64(i) / 1020.0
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
				if lumIdx > 1020 {
					lumIdx = 1020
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
		if featherPx > 0 {
			applyAlphaFeather(dst, featherPx)
		}
		if spec.EdgeShift != 0 {
			shiftAlphaEdge(dst, spec.EdgeShift)
		}
		if spec.DecontaminateEdges {
			decontaminateEdges(dst)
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
					dst.Pix[off] = 0
					dst.Pix[off+1] = 0
					dst.Pix[off+2] = 0
					dst.Pix[off+3] = 0
				} else if feather > 0 && d2 < maxFeatherSq {
					d := math.Sqrt(float64(d2))
					ratio := (d - maxDist) / feather
					dst.Pix[off+3] = uint8(math.Round(float64(a) * ratio))
				}
			}
		}
		if featherPx > 0 {
			applyAlphaFeather(dst, featherPx)
		}
		if spec.EdgeShift != 0 {
			shiftAlphaEdge(dst, spec.EdgeShift)
		}
		if spec.DecontaminateEdges {
			decontaminateEdges(dst)
		}
		return dst, nil

	default: // BGRemoveCornerFlood (scanline flood fill)
		bgR, bgG, bgB := estimateBorderBackgroundRGB(dst)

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
		if featherPx > 0 {
			applyAlphaFeather(dst, featherPx)
		}
		if spec.EdgeShift != 0 {
			shiftAlphaEdge(dst, spec.EdgeShift)
		}
		if spec.DecontaminateEdges {
			decontaminateEdges(dst)
		}
		return dst, nil
	}
}

func estimateBorderBackgroundRGB(dst *image.NRGBA) (int32, int32, int32) {
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	var sumR, sumG, sumB, cnt int
	sample := func(x, y int) {
		off := y*dst.Stride + x*4
		if dst.Pix[off+3] < 128 {
			return
		}
		sumR += int(dst.Pix[off])
		sumG += int(dst.Pix[off+1])
		sumB += int(dst.Pix[off+2])
		cnt++
	}
	// Prioritize top/left/right corners + top edge samples so portrait shoulders at bottom corners don't skew.
	sample(0, 0)
	sample(w-1, 0)
	if cnt == 0 {
		sample(0, h-1)
		sample(w-1, h-1)
	}
	if cnt == 0 {
		step := max(1, w/8)
		for x := 0; x < w; x += step {
			sample(x, 0)
		}
	}
	if cnt == 0 {
		return 255, 255, 255
	}
	return int32((sumR + cnt/2) / cnt), int32((sumG + cnt/2) / cnt), int32((sumB + cnt/2) / cnt)
}

// applyAlphaFeather smooths the alpha channel around semi-transparent/opaque edges
// using a fast separable box blur, zeroing RGB where alpha becomes 0.
func applyAlphaFeather(dst *image.NRGBA, radius int) {
	radius = min(max(radius, 0), 64)
	if radius == 0 || dst == nil {
		return
	}
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 1 || h <= 1 {
		return
	}
	// Scale UI feather slider (1..30) to a subtle pixel blur radius (1..10).
	r := max(1, min(radius/3+1, 10))
	tmp := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		row := y * dst.Stride
		sum := 0
		win := 2*r + 1
		for x := -r; x <= r; x++ {
			cx := min(max(x, 0), w-1)
			sum += int(dst.Pix[row+cx*4+3])
		}
		for x := 0; x < w; x++ {
			tmp[y*w+x] = uint8(sum / win)
			xOut := min(max(x-r, 0), w-1)
			xIn := min(max(x+r+1, 0), w-1)
			sum += int(dst.Pix[row+xIn*4+3]) - int(dst.Pix[row+xOut*4+3])
		}
	}
	for x := 0; x < w; x++ {
		sum := 0
		win := 2*r + 1
		for y := -r; y <= r; y++ {
			cy := min(max(y, 0), h-1)
			sum += int(tmp[cy*w+x])
		}
		for y := 0; y < h; y++ {
			off := y*dst.Stride + x*4
			origA := dst.Pix[off+3]
			blurred := uint8(sum / win)
			// Only feather near edges (never make fully transparent interior opaque).
			if origA == 0 && blurred < 8 {
				blurred = 0
			}
			dst.Pix[off+3] = blurred
			if blurred == 0 {
				dst.Pix[off] = 0
				dst.Pix[off+1] = 0
				dst.Pix[off+2] = 0
			}
			yOut := min(max(y-r, 0), h-1)
			yIn := min(max(y+r+1, 0), h-1)
			sum += int(tmp[yIn*w+x]) - int(tmp[yOut*w+x])
		}
	}
}

// shiftAlphaEdge erodes (shift < 0) or dilates (shift > 0) the alpha matte by |shift| pixels.
func shiftAlphaEdge(dst *image.NRGBA, shift int) {
	if dst == nil || shift == 0 {
		return
	}
	r := min(max(absInt(shift), 1), 4)
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	orig := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		row := y * dst.Stride
		for x := 0; x < w; x++ {
			orig[y*w+x] = dst.Pix[row+x*4+3]
		}
	}
	erode := shift < 0
	for y := 0; y < h; y++ {
		row := y * dst.Stride
		for x := 0; x < w; x++ {
			val := orig[y*w+x]
			for dy := -r; dy <= r; dy++ {
				ny := min(max(y+dy, 0), h-1)
				nRow := ny * w
				for dx := -r; dx <= r; dx++ {
					nx := min(max(x+dx, 0), w-1)
					v := orig[nRow+nx]
					if erode {
						if v < val {
							val = v
						}
					} else if v > val {
						val = v
					}
				}
			}
			off := row + x*4
			dst.Pix[off+3] = val
			if val == 0 {
				dst.Pix[off] = 0
				dst.Pix[off+1] = 0
				dst.Pix[off+2] = 0
			}
		}
	}
}

// decontaminateEdges replaces color-contaminated semi-transparent edge RGB
// with the nearest opaque foreground pixel color to eliminate halos.
func decontaminateEdges(dst *image.NRGBA) {
	if dst == nil {
		return
	}
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		row := y * dst.Stride
		for x := 0; x < w; x++ {
			off := row + x*4
			a := dst.Pix[off+3]
			if a == 0 || a >= 245 {
				continue
			}
			var sr, sg, sb, cnt int
			for dy := -2; dy <= 2; dy++ {
				ny := y + dy
				if ny < 0 || ny >= h {
					continue
				}
				nRow := ny * dst.Stride
				for dx := -2; dx <= 2; dx++ {
					nx := x + dx
					if nx < 0 || nx >= w {
						continue
					}
					no := nRow + nx*4
					if dst.Pix[no+3] >= 245 {
						sr += int(dst.Pix[no])
						sg += int(dst.Pix[no+1])
						sb += int(dst.Pix[no+2])
						cnt++
					}
				}
			}
			if cnt > 0 {
				dst.Pix[off] = uint8(sr / cnt)
				dst.Pix[off+1] = uint8(sg / cnt)
				dst.Pix[off+2] = uint8(sb / cnt)
			}
		}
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

	// Project 4 pixel corners to find min/max along gradient axis.
	minP, maxP := math.Inf(1), math.Inf(-1)
	fw := float64(max(w-1, 1))
	fh := float64(max(h-1, 1))
	for _, pt := range [4][2]float64{{0, 0}, {fw, 0}, {0, fh}, {fw, fh}} {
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	filled := imaging.Fill(bgImg, w, h, imaging.Center, imaging.Lanczos)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
