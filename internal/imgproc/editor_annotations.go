package imgproc

import (
	"fmt"
	"image"
	"image/color"
	"math"

	"github.com/disintegration/imaging"
)

// ApplyAdjustments applies global color/tone presets and sliders onto a copy of img.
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
