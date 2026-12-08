package imgproc

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
)

// ApplyAdjustments applies global color/tone presets and sliders onto a copy of img.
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
