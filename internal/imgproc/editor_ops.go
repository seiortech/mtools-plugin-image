package imgproc

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"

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

// ApplyEditStack executes global adjustments, ordered non-destructive edit operations,
// and optional watermark onto src.
func ApplyEditStack(ctx context.Context, src image.Image, stack EditStack, aiSpec InpaintAISpec) (*image.NRGBA, error) {
	if src == nil {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	dst := imageToNRGBACopy(src)
	var err error
	dst, err = ApplyAdjustments(ctx, dst, stack.Adjust)
	if err != nil {
		return nil, err
	}

	// Only allocate an immutable baseline copy if an active non-hidden BrushEraseRestore op exists.
	var orig *image.NRGBA
	for _, op := range stack.ActiveOps() {
		if !op.Hidden && op.Kind == EditOpBrush && op.Brush != nil && op.Brush.Mode == BrushEraseRestore {
			orig = imageToNRGBACopy(dst)
			break
		}
	}

	for _, op := range stack.ActiveOps() {
		if op.Hidden {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch op.Kind {
		case EditOpInpaint:
			if op.Inpaint == nil || len(op.Inpaint.Strokes) == 0 {
				continue
			}
			w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
			dilate := op.Inpaint.DilatePx
			if dilate <= 0 {
				dilate = 2
			}
			mask := BuildMaskFromStrokes(w, h, op.Inpaint.Strokes, op.Inpaint.AutoFillLoops, dilate)
			if _, _, _, _, ok := maskBoundingBox(mask, w, h); !ok {
				continue
			}
			switch op.Inpaint.Engine {
			case InpaintEngineAI:
				dst, err = InpaintAI(ctx, dst, mask, aiSpec)
			case InpaintEnginePatchMatch:
				dst, err = InpaintPatchMatch(ctx, dst, mask, 3)
			default:
				dst, err = InpaintTelea(ctx, dst, mask, 5)
			}
			if err != nil {
				return nil, err
			}

		case EditOpFillBG:
			if op.FillBG == nil {
				continue
			}
			fg := dst
			if op.FillBG.RemoveFirst {
				fg, err = RemoveBackgroundPureGo(ctx, dst, op.FillBG.Spec)
				if err != nil {
					return nil, err
				}
			}
			comp, cerr := CompositeBackgroundWithSpec(ctx, fg, op.FillBG.Spec)
			if cerr != nil {
				return nil, cerr
			}
			dst = imageToNRGBACopy(comp)

		case EditOpFloodFill:
			if op.FloodFill != nil {
				if err := applyFloodFillOp(ctx, dst, *op.FloodFill); err != nil {
					return nil, err
				}
			}

		case EditOpBrush:
			if op.Brush != nil {
				applyBrushOp(dst, orig, *op.Brush)
			}

		case EditOpClone:
			if op.Clone != nil {
				applyCloneOp(dst, *op.Clone)
			}

		case EditOpRedact:
			if op.Redact != nil {
				applyRedactOp(dst, *op.Redact)
			}

		case EditOpShape:
			if op.Shape != nil {
				applyShapeOp(dst, *op.Shape)
			}

		case EditOpText:
			if op.Text != nil {
				RenderTextOp(dst, *op.Text)
			}
		case EditOpCallout:
			if op.Callout != nil {
				applyCalloutOp(dst, *op.Callout)
			}

		case EditOpAIPrompt:
			if op.AIPrompt == nil || strings.TrimSpace(op.AIPrompt.ResultPath) == "" {
				continue
			}
			decoded, _, derr := DecodeImage(op.AIPrompt.ResultPath, 0, 0)
			if derr != nil {
				return nil, fmt.Errorf("%w: %v", ErrMissingAIResult, derr)
			}
			var mask []uint8
			if len(op.AIPrompt.Strokes) > 0 {
				w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
				mask = BuildMaskFromStrokes(w, h, op.AIPrompt.Strokes, op.AIPrompt.AutoFillLoops, 2)
			}
			feather := op.AIPrompt.FeatherPx
			if feather < 0 {
				feather = 0
			}
			dst = CompositePromptResult(dst, decoded, mask, feather)
		}
	}

	if stack.Watermark.Enabled {
		if err := ApplyWatermark(dst, stack.Watermark); err != nil {
			return nil, err
		}
	}
	return dst, nil
}

func applyFloodFillOp(ctx context.Context, dst *image.NRGBA, op FloodFillOp) error {
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	sx := clampIntLocal(int(math.Round(op.Origin.X*float64(w))), 0, w-1)
	sy := clampIntLocal(int(math.Round(op.Origin.Y*float64(h))), 0, h-1)

	var fillCol color.RGBA
	if !op.Erase {
		c, err := ParseHexColor(op.ColorHex)
		if err != nil {
			return nil
		}
		fillCol = c
	}

	sOff := sy*dst.Stride + sx*4
	sr, sg, sb, sa := int32(dst.Pix[sOff]), int32(dst.Pix[sOff+1]), int32(dst.Pix[sOff+2]), int32(dst.Pix[sOff+3])
	tol := op.Tolerance
	if tol <= 0 {
		tol = 24
	}
	if tol > 100 {
		tol = 100
	}
	maxDist := float64(tol) * 2.5
	maxDistSq := int32(maxDist * maxDist)

	visited := make([]uint8, w*h)
	matches := func(x, y int) bool {
		o := y*dst.Stride + x*4
		if sa == 0 && dst.Pix[o+3] == 0 {
			return true
		}
		dr := int32(dst.Pix[o]) - sr
		dg := int32(dst.Pix[o+1]) - sg
		db := int32(dst.Pix[o+2]) - sb
		da := int32(dst.Pix[o+3]) - sa
		return dr*dr+dg*dg+db*db+da*da <= maxDistSq
	}

	stack := make([]floodSpan, 0, 256)
	pushRuns := func(y, x0, x1 int) {
		if y < 0 || y >= h {
			return
		}
		row := y * w
		x := x0
		for x <= x1 {
			if visited[row+x] != 0 || !matches(x, y) {
				x++
				continue
			}
			rx0 := x
			for rx0 > 0 && visited[row+rx0-1] == 0 && matches(rx0-1, y) {
				rx0--
			}
			rx1 := x
			for rx1+1 < w && visited[row+rx1+1] == 0 && matches(rx1+1, y) {
				rx1++
			}
			for kx := rx0; kx <= rx1; kx++ {
				visited[row+kx] = 1
			}
			stack = append(stack, floodSpan{y: int32(y), x0: int32(rx0), x1: int32(rx1)})
			x = rx1 + 1
		}
	}

	pushRuns(sy, sx, sx)
	iters := 0
	for len(stack) > 0 {
		if iters&1023 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		iters++
		sp := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		pushRuns(int(sp.y)-1, int(sp.x0), int(sp.x1))
		pushRuns(int(sp.y)+1, int(sp.x0), int(sp.x1))
	}

	for y := 0; y < h; y++ {
		row := y * w
		dRow := y * dst.Stride
		for x := 0; x < w; x++ {
			if visited[row+x] == 0 {
				continue
			}
			o := dRow + x*4
			if op.Erase {
				dst.Pix[o] = 0
				dst.Pix[o+1] = 0
				dst.Pix[o+2] = 0
				dst.Pix[o+3] = 0
			} else {
				dst.Pix[o] = fillCol.R
				dst.Pix[o+1] = fillCol.G
				dst.Pix[o+2] = fillCol.B
				dst.Pix[o+3] = fillCol.A
			}
		}
	}
	return nil
}

func blendPixelNRGBA(dst *image.NRGBA, x, y int, col color.RGBA, cov float64) {
	if cov <= 0 || dst == nil {
		return
	}
	if cov > 1 {
		cov = 1
	}
	b := dst.Bounds()
	if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
		return
	}
	do := y*dst.Stride + x*4
	sa := cov * (float64(col.A) / 255.0)
	da := float64(dst.Pix[do+3]) / 255.0
	outA := sa + da*(1-sa)
	if outA <= 1e-6 {
		dst.Pix[do], dst.Pix[do+1], dst.Pix[do+2], dst.Pix[do+3] = 0, 0, 0, 0
		return
	}
	dst.Pix[do] = uint8(clampFloat255((float64(col.R)*sa + float64(dst.Pix[do])*da*(1-sa)) / outA))
	dst.Pix[do+1] = uint8(clampFloat255((float64(col.G)*sa + float64(dst.Pix[do+1])*da*(1-sa)) / outA))
	dst.Pix[do+2] = uint8(clampFloat255((float64(col.B)*sa + float64(dst.Pix[do+2])*da*(1-sa)) / outA))
	dst.Pix[do+3] = uint8(clampFloat255(outA * 255.0))
}

func applyBrushOp(dst, orig *image.NRGBA, op BrushOp) {
	if len(op.Points) == 0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return
	}
	col, err := ParseHexColor(op.ColorHex)
	if err != nil {
		col = color.RGBA{R: 217, G: 56, B: 41, A: 255}
	}
	opacity := op.Opacity
	if opacity <= 0 {
		opacity = 1.0
	} else if opacity > 1.0 {
		opacity = 1.0
	}
	if op.Mode == BrushHighlighter && opacity > 0.55 {
		opacity = 0.45
	}

	radius := max(1.0, op.DiameterFrac*float64(min(w, h))/2.0)
	// Compute per-pixel max coverage [0..1] across all segments so overlapping joints never double-darken.
	cov := make([]float32, w*h)
	minX, minY := w, h
	maxX, maxY := -1, -1
	markCapsule := func(x0, y0, x1, y1 float64) {
		bx0 := max(0, int(math.Floor(min(x0, x1)-radius-1)))
		bx1 := min(w-1, int(math.Ceil(max(x0, x1)+radius+1)))
		by0 := max(0, int(math.Floor(min(y0, y1)-radius-1)))
		by1 := min(h-1, int(math.Ceil(max(y0, y1)+radius+1)))
		if bx0 < minX {
			minX = bx0
		}
		if bx1 > maxX {
			maxX = bx1
		}
		if by0 < minY {
			minY = by0
		}
		if by1 > maxY {
			maxY = by1
		}
		for y := by0; y <= by1; y++ {
			row := y * w
			fy := float64(y)
			for x := bx0; x <= bx1; x++ {
				d := distPointToSegment(float64(x), fy, x0, y0, x1, y1)
				if d <= radius+0.8 {
					alpha := float32(clampUnit(radius + 0.8 - d))
					if alpha > cov[row+x] {
						cov[row+x] = alpha
					}
				}
			}
		}
	}

	if len(op.Points) == 1 {
		px, py := op.Points[0].X*float64(w), op.Points[0].Y*float64(h)
		markCapsule(px, py, px, py)
	} else {
		for i := 0; i < len(op.Points)-1; i++ {
			markCapsule(
				op.Points[i].X*float64(w), op.Points[i].Y*float64(h),
				op.Points[i+1].X*float64(w), op.Points[i+1].Y*float64(h),
			)
		}
	}
	if maxX < minX || maxY < minY {
		return
	}

	for y := minY; y <= maxY; y++ {
		cRow := y * w
		dRow := y * dst.Stride
		oRow := 0
		if orig != nil {
			oRow = y * orig.Stride
		}
		for x := minX; x <= maxX; x++ {
			cVal := float64(cov[cRow+x])
			if cVal <= 0.001 {
				continue
			}
			a := cVal * opacity
			do := dRow + x*4
			switch op.Mode {
			case BrushEraseAlpha:
				dst.Pix[do+3] = uint8(math.Round(float64(dst.Pix[do+3]) * (1.0 - a)))
			case BrushEraseRestore:
				if orig == nil {
					continue
				}
				oo := oRow + x*4
				// Premultiplied-alpha lerp so transparent pixels never cause dark fringes.
				da := float64(dst.Pix[do+3]) / 255.0
				oa := float64(orig.Pix[oo+3]) / 255.0
				outA := da*(1-a) + oa*a
				if outA > 1e-6 {
					dst.Pix[do] = uint8(clampFloat255((float64(dst.Pix[do])*da*(1-a) + float64(orig.Pix[oo])*oa*a) / outA))
					dst.Pix[do+1] = uint8(clampFloat255((float64(dst.Pix[do+1])*da*(1-a) + float64(orig.Pix[oo+1])*oa*a) / outA))
					dst.Pix[do+2] = uint8(clampFloat255((float64(dst.Pix[do+2])*da*(1-a) + float64(orig.Pix[oo+2])*oa*a) / outA))
					dst.Pix[do+3] = uint8(clampFloat255(outA * 255.0))
				} else {
					dst.Pix[do], dst.Pix[do+1], dst.Pix[do+2], dst.Pix[do+3] = 0, 0, 0, 0
				}
			case BrushHighlighter:
				// Multiply-like highlight tinting over image pixels.
				mr := float64(dst.Pix[do]) * float64(col.R) / 255.0
				mg := float64(dst.Pix[do+1]) * float64(col.G) / 255.0
				mb := float64(dst.Pix[do+2]) * float64(col.B) / 255.0
				dst.Pix[do] = uint8(clampFloat255(float64(dst.Pix[do])*(1-a) + mr*a))
				dst.Pix[do+1] = uint8(clampFloat255(float64(dst.Pix[do+1])*(1-a) + mg*a))
				dst.Pix[do+2] = uint8(clampFloat255(float64(dst.Pix[do+2])*(1-a) + mb*a))
			default: // BrushPaint
				sa := a * (float64(col.A) / 255.0)
				da := float64(dst.Pix[do+3]) / 255.0
				outA := sa + da*(1-sa)
				if outA > 1e-6 {
					dst.Pix[do] = uint8(clampFloat255((float64(col.R)*sa + float64(dst.Pix[do])*da*(1-sa)) / outA))
					dst.Pix[do+1] = uint8(clampFloat255((float64(col.G)*sa + float64(dst.Pix[do+1])*da*(1-sa)) / outA))
					dst.Pix[do+2] = uint8(clampFloat255((float64(col.B)*sa + float64(dst.Pix[do+2])*da*(1-sa)) / outA))
					dst.Pix[do+3] = uint8(clampFloat255(outA * 255.0))
				}
			}
		}
	}
}

func applyCloneOp(dst *image.NRGBA, op CloneOp) {
	if len(op.Points) == 0 {
		return
	}
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return
	}
	snap := imageToNRGBACopy(dst)
	offX := (op.Src.X - op.Points[0].X) * float64(w)
	offY := (op.Src.Y - op.Points[0].Y) * float64(h)
	opacity := op.Opacity
	if opacity <= 0 {
		opacity = 1.0
	} else if opacity > 1.0 {
		opacity = 1.0
	}
	radius := max(2.0, op.DiameterFrac*float64(min(w, h))/2.0)

	cov := make([]float32, w*h)
	minX, minY := w, h
	maxX, maxY := -1, -1
	markSeg := func(x0, y0, x1, y1 float64) {
		bx0 := max(0, int(math.Floor(min(x0, x1)-radius-1)))
		bx1 := min(w-1, int(math.Ceil(max(x0, x1)+radius+1)))
		by0 := max(0, int(math.Floor(min(y0, y1)-radius-1)))
		by1 := min(h-1, int(math.Ceil(max(y0, y1)+radius+1)))
		if bx0 < minX {
			minX = bx0
		}
		if bx1 > maxX {
			maxX = bx1
		}
		if by0 < minY {
			minY = by0
		}
		if by1 > maxY {
			maxY = by1
		}
		for y := by0; y <= by1; y++ {
			row := y * w
			for x := bx0; x <= bx1; x++ {
				d := distPointToSegment(float64(x), float64(y), x0, y0, x1, y1)
				if d <= radius {
					// Soft feather on outer 25% of clone stamp radius.
					feather := clampUnit((radius - d) / max(1.0, radius*0.25))
					if float32(feather) > cov[row+x] {
						cov[row+x] = float32(feather)
					}
				}
			}
		}
	}
	if len(op.Points) == 1 {
		px, py := op.Points[0].X*float64(w), op.Points[0].Y*float64(h)
		markSeg(px, py, px, py)
	} else {
		for i := 0; i < len(op.Points)-1; i++ {
			markSeg(
				op.Points[i].X*float64(w), op.Points[i].Y*float64(h),
				op.Points[i+1].X*float64(w), op.Points[i+1].Y*float64(h),
			)
		}
	}
	for y := minY; y <= maxY; y++ {
		sy := clampIntLocal(int(math.Round(float64(y)+offY)), 0, h-1)
		cRow := y * w
		dRow := y * dst.Stride
		sRow := sy * snap.Stride
		for x := minX; x <= maxX; x++ {
			a := float64(cov[cRow+x]) * opacity
			if a <= 0.001 {
				continue
			}
			sx := clampIntLocal(int(math.Round(float64(x)+offX)), 0, w-1)
			do := dRow + x*4
			so := sRow + sx*4
			da := float64(dst.Pix[do+3]) / 255.0
			sa := float64(snap.Pix[so+3]) / 255.0
			outA := da*(1-a) + sa*a
			if outA > 1e-6 {
				dst.Pix[do] = uint8(clampFloat255((float64(dst.Pix[do])*da*(1-a) + float64(snap.Pix[so])*sa*a) / outA))
				dst.Pix[do+1] = uint8(clampFloat255((float64(dst.Pix[do+1])*da*(1-a) + float64(snap.Pix[so+1])*sa*a) / outA))
				dst.Pix[do+2] = uint8(clampFloat255((float64(dst.Pix[do+2])*da*(1-a) + float64(snap.Pix[so+2])*sa*a) / outA))
				dst.Pix[do+3] = uint8(clampFloat255(outA * 255.0))
			} else {
				dst.Pix[do], dst.Pix[do+1], dst.Pix[do+2], dst.Pix[do+3] = 0, 0, 0, 0
			}
		}
	}
}

func applyRedactOp(dst *image.NRGBA, op RedactOp) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return
	}
	var mask []uint8
	var rx0, ry0, rx1, ry1 int
	if op.Rect != nil {
		rc := op.Rect.Clamp()
		rx0 = clampIntLocal(int(math.Floor(rc.X*float64(w))), 0, w-1)
		ry0 = clampIntLocal(int(math.Floor(rc.Y*float64(h))), 0, h-1)
		rx1 = clampIntLocal(int(math.Ceil((rc.X+rc.W)*float64(w))), 0, w-1)
		ry1 = clampIntLocal(int(math.Ceil((rc.Y+rc.H)*float64(h))), 0, h-1)
		if rx1 <= rx0 || ry1 <= ry0 {
			return
		}
	} else if len(op.Strokes) > 0 {
		mask = BuildMaskFromStrokes(w, h, op.Strokes, false, 0)
		var ok bool
		rx0, ry0, rx1, ry1, ok = maskBoundingBox(mask, w, h)
		if !ok {
			return
		}
	} else {
		return
	}

	strength := op.Strength
	if strength <= 0 {
		strength = 14
	}
	if op.Mode == RedactBlur {
		sigma := clampFloatRange(float64(strength), 2, 40)
		pad := int(math.Ceil(sigma * 2))
		px0 := max(0, rx0-pad)
		py0 := max(0, ry0-pad)
		px1 := min(w, rx1+1+pad)
		py1 := min(h, ry1+1+pad)
		sub := imaging.Crop(dst, image.Rect(px0, py0, px1, py1))
		blurred := imaging.Blur(sub, sigma)
		for y := ry0; y <= ry1; y++ {
			dRow := y * dst.Stride
			bRow := (y - py0) * blurred.Stride
			mRow := y * w
			for x := rx0; x <= rx1; x++ {
				if mask != nil && mask[mRow+x] <= 127 {
					continue
				}
				do := dRow + x*4
				bo := bRow + (x-px0)*4
				dst.Pix[do] = blurred.Pix[bo]
				dst.Pix[do+1] = blurred.Pix[bo+1]
				dst.Pix[do+2] = blurred.Pix[bo+2]
				dst.Pix[do+3] = blurred.Pix[bo+3]
			}
		}
		return
	}

	// Mosaic Pixelate
	block := clampIntLocal(max(4, (min(w, h)*strength)/400), 4, 96)
	for by := ry0; by <= ry1; by += block {
		byEnd := min(ry1+1, by+block)
		for bx := rx0; bx <= rx1; bx += block {
			bxEnd := min(rx1+1, bx+block)
			var sr, sg, sb, sa, cnt int
			for y := by; y < byEnd; y++ {
				row := y * dst.Stride
				mRow := y * w
				for x := bx; x < bxEnd; x++ {
					if mask != nil && mask[mRow+x] <= 127 {
						continue
					}
					o := row + x*4
					sr += int(dst.Pix[o])
					sg += int(dst.Pix[o+1])
					sb += int(dst.Pix[o+2])
					sa += int(dst.Pix[o+3])
					cnt++
				}
			}
			if cnt == 0 {
				continue
			}
			ar := uint8(sr / cnt)
			ag := uint8(sg / cnt)
			ab := uint8(sb / cnt)
			aa := uint8(sa / cnt)
			for y := by; y < byEnd; y++ {
				row := y * dst.Stride
				mRow := y * w
				for x := bx; x < bxEnd; x++ {
					if mask != nil && mask[mRow+x] <= 127 {
						continue
					}
					o := row + x*4
					dst.Pix[o] = ar
					dst.Pix[o+1] = ag
					dst.Pix[o+2] = ab
					dst.Pix[o+3] = aa
				}
			}
		}
	}
}

func applyShapeOp(dst *image.NRGBA, op ShapeOp) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return
	}
	col, err := ParseHexColor(op.ColorHex)
	if err != nil {
		col = color.RGBA{R: 217, G: 56, B: 41, A: 255}
	}
	opacity := op.Opacity
	if opacity <= 0 {
		opacity = 1.0
	} else if opacity > 1.0 {
		opacity = 1.0
	}
	sw := max(2.0, op.StrokeFrac*float64(min(w, h)))
	halfW := sw / 2.0

	x0, y0 := op.Start.X*float64(w), op.Start.Y*float64(h)
	x1, y1 := op.End.X*float64(w), op.End.Y*float64(h)

	blendPx := func(x, y int, cov float64) {
		if x < 0 || x >= w || y < 0 || y >= h || cov <= 0.001 {
			return
		}
		sa := clampUnit(cov) * opacity * (float64(col.A) / 255.0)
		o := y*dst.Stride + x*4
		da := float64(dst.Pix[o+3]) / 255.0
		outA := sa + da*(1-sa)
		if outA > 1e-6 {
			dst.Pix[o] = uint8(clampFloat255((float64(col.R)*sa + float64(dst.Pix[o])*da*(1-sa)) / outA))
			dst.Pix[o+1] = uint8(clampFloat255((float64(col.G)*sa + float64(dst.Pix[o+1])*da*(1-sa)) / outA))
			dst.Pix[o+2] = uint8(clampFloat255((float64(col.B)*sa + float64(dst.Pix[o+2])*da*(1-sa)) / outA))
			dst.Pix[o+3] = uint8(clampFloat255(outA * 255.0))
		}
	}

	switch op.Kind {
	case ShapeRect:
		lx0, lx1 := min(x0, x1), max(x0, x1)
		ly0, ly1 := min(y0, y1), max(y0, y1)
		bx0 := max(0, int(math.Floor(lx0-halfW-1)))
		bx1 := min(w-1, int(math.Ceil(lx1+halfW+1)))
		by0 := max(0, int(math.Floor(ly0-halfW-1)))
		by1 := min(h-1, int(math.Ceil(ly1+halfW+1)))
		for y := by0; y <= by1; y++ {
			for x := bx0; x <= bx1; x++ {
				fx, fy := float64(x), float64(y)
				if op.Filled && fx >= lx0 && fx <= lx1 && fy >= ly0 && fy <= ly1 {
					blendPx(x, y, 1.0)
					continue
				}
				dTop := distPointToSegment(fx, fy, lx0, ly0, lx1, ly0)
				dBot := distPointToSegment(fx, fy, lx0, ly1, lx1, ly1)
				dLeft := distPointToSegment(fx, fy, lx0, ly0, lx0, ly1)
				dRight := distPointToSegment(fx, fy, lx1, ly0, lx1, ly1)
				d := min(min(dTop, dBot), min(dLeft, dRight))
				if d <= halfW+0.8 {
					blendPx(x, y, halfW+0.8-d)
				}
			}
		}

	case ShapeEllipse:
		cx, cy := (x0+x1)/2.0, (y0+y1)/2.0
		rx := max(1.0, math.Abs(x1-x0)/2.0)
		ry := max(1.0, math.Abs(y1-y0)/2.0)
		bx0 := max(0, int(math.Floor(cx-rx-halfW-2)))
		bx1 := min(w-1, int(math.Ceil(cx+rx+halfW+2)))
		by0 := max(0, int(math.Floor(cy-ry-halfW-2)))
		by1 := min(h-1, int(math.Ceil(cy+ry+halfW+2)))
		for y := by0; y <= by1; y++ {
			for x := bx0; x <= bx1; x++ {
				nx := (float64(x) - cx) / rx
				ny := (float64(y) - cy) / ry
				rNorm := math.Hypot(nx, ny)
				if op.Filled && rNorm <= 1.0 {
					blendPx(x, y, 1.0)
					continue
				}
				// Approximate pixel distance to ellipse boundary.
				grad := math.Hypot(nx/rx, ny/ry)
				if grad < 1e-6 {
					continue
				}
				d := math.Abs(rNorm-1.0) / grad
				if d <= halfW+0.8 {
					blendPx(x, y, halfW+0.8-d)
				}
			}
		}

	case ShapeLine, ShapeArrow:
		ang := math.Atan2(y1-y0, x1-x0)
		headLen := max(sw*3.5, 14.0)
		wx1 := x1 + headLen*math.Cos(ang+2.65)
		wy1 := y1 + headLen*math.Sin(ang+2.65)
		wx2 := x1 + headLen*math.Cos(ang-2.65)
		wy2 := y1 + headLen*math.Sin(ang-2.65)

		bx0 := max(0, int(math.Floor(min(min(x0, x1), min(wx1, wx2))-halfW-2)))
		bx1 := min(w-1, int(math.Ceil(max(max(x0, x1), max(wx1, wx2))+halfW+2)))
		by0 := max(0, int(math.Floor(min(min(y0, y1), min(wy1, wy2))-halfW-2)))
		by1 := min(h-1, int(math.Ceil(max(max(y0, y1), max(wy1, wy2))+halfW+2)))

		hasHead := op.Kind == ShapeArrow && math.Hypot(x1-x0, y1-y0) > 4
		for y := by0; y <= by1; y++ {
			for x := bx0; x <= bx1; x++ {
				fx, fy := float64(x), float64(y)
				d := distPointToSegment(fx, fy, x0, y0, x1, y1)
				if hasHead {
					d = min(d, distPointToSegment(fx, fy, x1, y1, wx1, wy1))
					d = min(d, distPointToSegment(fx, fy, x1, y1, wx2, wy2))
				}
				if d <= halfW+0.8 {
					blendPx(x, y, halfW+0.8-d)
				}
			}
		}
	}
}

func distPointToSegment(px, py, x0, y0, x1, y1 float64) float64 {
	dx, dy := x1-x0, y1-y0
	l2 := dx*dx + dy*dy
	if l2 < 1e-9 {
		return math.Hypot(px-x0, py-y0)
	}
	t := ((px-x0)*dx + (py-y0)*dy) / l2
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return math.Hypot(px-(x0+t*dx), py-(y0+t*dy))
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func applyCalloutOp(dst *image.NRGBA, op CalloutOp) {
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return
	}
	col, err := ParseHexColor(op.ColorHex)
	if err != nil {
		col = color.RGBA{R: 122, G: 46, B: 46, A: 255}
	}
	rFrac := op.RadiusFrac
	if rFrac <= 0 {
		rFrac = 0.028
	}
	rad := max(10.0, min(rFrac*float64(min(w, h)), 96.0))
	cx := clampUnit(op.X) * float64(w)
	cy := clampUnit(op.Y) * float64(h)

	bx0 := max(0, int(math.Floor(cx-rad-3)))
	bx1 := min(w-1, int(math.Ceil(cx+rad+3)))
	by0 := max(0, int(math.Floor(cy-rad-3)))
	by1 := min(h-1, int(math.Ceil(cy+rad+3)))
	borderCol := color.RGBA{R: 247, G: 249, B: 243, A: 255}
	for y := by0; y <= by1; y++ {
		for x := bx0; x <= bx1; x++ {
			d := math.Hypot(float64(x)-cx, float64(y)-cy)
			if d <= rad-2 {
				blendPixelNRGBA(dst, x, y, col, 1.0)
			} else if d <= rad+1.0 {
				aa := clampUnit(rad + 1.0 - d)
				blendPixelNRGBA(dst, x, y, borderCol, aa)
			}
		}
	}

	num := op.Number
	if num <= 0 {
		num = 1
	}
	txt := fmt.Sprintf("%d", num)
	boxFrac := (rad * 2.0) / float64(min(w, h))
	RenderTextOp(dst, TextOp{
		Text: txt,
		Rect: RectNorm{
			X: clampUnit((cx - rad*0.75) / float64(w)),
			Y: clampUnit((cy - rad*0.85) / float64(h)),
			W: clampUnit((rad * 1.8) / float64(w)),
			H: clampUnit((rad * 1.8) / float64(h)),
		},
		FontStyle:    FontBold,
		FontSizeFrac: boxFrac * 0.55,
		ColorHex:     "#F7F9F3",
		Opacity:      1.0,
	})
}
