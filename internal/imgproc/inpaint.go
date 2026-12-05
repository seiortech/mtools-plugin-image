package imgproc

import (
	"container/heap"
	"context"
	"image"
	"math"
	"math/rand/v2"
	"sort"
)

// BuildMaskFromStrokes rasterizes normalized brush strokes into a w*h binary mask
// (255 = erase/inpaint, 0 = keep). When autoFillLoops is enabled, closed or nearly-closed
// strokes automatically fill their interior like Samsung Object Eraser.
func BuildMaskFromStrokes(w, h int, strokes []MaskStroke, autoFillLoops bool, dilatePx int) []uint8 {
	if w <= 0 || h <= 0 {
		return nil
	}
	mask := make([]uint8, w*h)
	minDim := float64(min(w, h))

	for _, s := range strokes {
		if len(s.Points) == 0 {
			continue
		}
		diamPx := max(2.0, s.DiameterFrac*minDim)
		radius := max(1.0, diamPx/2.0)
		val := uint8(255)
		if s.Eraser {
			val = 0
		}

		if len(s.Points) == 1 {
			cx := s.Points[0].X * float64(w)
			cy := s.Points[0].Y * float64(h)
			paintMaskCircle(mask, w, h, cx, cy, radius, val)
			continue
		}

		for i := 0; i < len(s.Points)-1; i++ {
			x0, y0 := s.Points[i].X*float64(w), s.Points[i].Y*float64(h)
			x1, y1 := s.Points[i+1].X*float64(w), s.Points[i+1].Y*float64(h)
			paintMaskSegment(mask, w, h, x0, y0, x1, y1, radius, val)
		}

		if autoFillLoops && !s.Eraser && len(s.Points) >= 6 {
			p0x, p0y := s.Points[0].X*float64(w), s.Points[0].Y*float64(h)
			p1x, p1y := s.Points[len(s.Points)-1].X*float64(w), s.Points[len(s.Points)-1].Y*float64(h)
			closeThresh := max(diamPx*1.8, 0.08*minDim)
			if math.Hypot(p1x-p0x, p1y-p0y) <= closeThresh {
				fillPolygonMask(mask, w, h, s.Points)
			}
		}
	}

	if dilatePx > 0 {
		mask = dilateMask(mask, w, h, dilatePx)
	}
	return mask
}

func paintMaskCircle(mask []uint8, w, h int, cx, cy, r float64, val uint8) {
	x0 := max(0, int(math.Floor(cx-r)))
	x1 := min(w-1, int(math.Ceil(cx+r)))
	y0 := max(0, int(math.Floor(cy-r)))
	y1 := min(h-1, int(math.Ceil(cy+r)))
	r2 := r * r
	for y := y0; y <= y1; y++ {
		dy := float64(y) - cy
		dy2 := dy * dy
		row := y * w
		for x := x0; x <= x1; x++ {
			dx := float64(x) - cx
			if dx*dx+dy2 <= r2 {
				mask[row+x] = val
			}
		}
	}
}

func paintMaskSegment(mask []uint8, w, h int, x0, y0, x1, y1, r float64, val uint8) {
	dx, dy := x1-x0, y1-y0
	dist := math.Hypot(dx, dy)
	if dist < 0.5 {
		paintMaskCircle(mask, w, h, x0, y0, r, val)
		return
	}
	steps := max(1, int(math.Ceil(dist/max(0.5, r*0.45))))
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		paintMaskCircle(mask, w, h, x0+t*dx, y0+t*dy, r, val)
	}
}

func fillPolygonMask(mask []uint8, w, h int, pts []PointNorm) {
	n := len(pts)
	if n < 3 {
		return
	}
	px := make([]float64, n)
	py := make([]float64, n)
	minY, maxY := h-1, 0
	for i, p := range pts {
		px[i] = p.X * float64(w)
		py[i] = p.Y * float64(h)
		iy := int(math.Floor(py[i]))
		if iy < minY {
			minY = iy
		}
		if iy > maxY {
			maxY = iy
		}
	}
	minY = max(0, minY)
	maxY = min(h-1, maxY)
	var xs []int
	for y := minY; y <= maxY; y++ {
		fy := float64(y) + 0.5
		xs = xs[:0]
		j := n - 1
		for i := 0; i < n; i++ {
			yi, yj := py[i], py[j]
			if (yi < fy && yj >= fy) || (yj < fy && yi >= fy) {
				ix := px[i] + (fy-yi)/(yj-yi)*(px[j]-px[i])
				xs = append(xs, int(math.Round(ix)))
			}
			j = i
		}
		if len(xs) < 2 {
			continue
		}
		sort.Ints(xs)
		row := y * w
		for i := 0; i+1 < len(xs); i += 2 {
			x0 := max(0, xs[i])
			x1 := min(w-1, xs[i+1])
			for x := x0; x <= x1; x++ {
				mask[row+x] = 255
			}
		}
	}
}

func dilateMask(mask []uint8, w, h, r int) []uint8 {
	if r <= 0 {
		return mask
	}
	minX, minY, maxX, maxY, ok := maskBoundingBox(mask, w, h)
	if !ok {
		return make([]uint8, w*h)
	}
	rx0 := max(0, minX-r)
	ry0 := max(0, minY-r)
	rx1 := min(w-1, maxX+r)
	ry1 := min(h-1, maxY+r)
	rw := rx1 - rx0 + 1
	rh := ry1 - ry0 + 1

	tmp := make([]uint8, rw*rh)
	out := make([]uint8, w*h)
	for ly := 0; ly < rh; ly++ {
		gy := ry0 + ly
		row := gy * w
		tRow := ly * rw
		for lx := 0; lx < rw; lx++ {
			gx := rx0 + lx
			x0 := max(0, gx-r)
			x1 := min(w-1, gx+r)
			var m uint8
			for kx := x0; kx <= x1; kx++ {
				if mask[row+kx] > m {
					m = mask[row+kx]
					if m == 255 {
						break
					}
				}
			}
			tmp[tRow+lx] = m
		}
	}
	for ly := 0; ly < rh; ly++ {
		gy := ry0 + ly
		y0 := max(0, ly-r)
		y1 := min(rh-1, ly+r)
		outRow := gy * w
		for lx := 0; lx < rw; lx++ {
			var m uint8
			for ky := y0; ky <= y1; ky++ {
				if tmp[ky*rw+lx] > m {
					m = tmp[ky*rw+lx]
					if m == 255 {
						break
					}
				}
			}
			out[outRow+rx0+lx] = m
		}
	}
	return out
}

func maskBoundingBox(mask []uint8, w, h int) (minX, minY, maxX, maxY int, ok bool) {
	if w <= 0 || h <= 0 || len(mask) < w*h {
		return 0, 0, 0, 0, false
	}
	minX, minY = w, h
	maxX, maxY = -1, -1
	for y := 0; y < h; y++ {
		row := y * w
		for x := 0; x < w; x++ {
			if mask[row+x] > 127 {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX || maxY < minY {
		return 0, 0, 0, 0, false
	}
	return minX, minY, maxX, maxY, true
}

type fmmNode struct {
	idx int
	t   float32
}

type fmmMinHeap []fmmNode

func (h fmmMinHeap) Len() int           { return len(h) }
func (h fmmMinHeap) Less(i, j int) bool { return h[i].t < h[j].t }
func (h fmmMinHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *fmmMinHeap) Push(x any)        { *h = append(*h, x.(fmmNode)) }
func (h *fmmMinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// InpaintTelea removes masked objects using Alexandru Telea's (2004) Fast Marching Method
// operating strictly on a padded bounding box of the mask, leaving unmasked pixels untouched.
func InpaintTelea(ctx context.Context, src image.Image, mask []uint8, radius int) (*image.NRGBA, error) {
	if src == nil {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dst := imageToNRGBACopy(src)
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	minX, minY, maxX, maxY, ok := maskBoundingBox(mask, w, h)
	if !ok {
		return nil, ErrEmptyMask
	}
	if radius <= 0 {
		radius = 5
	}
	if radius > 16 {
		radius = 16
	}

	pad := max(radius*4, 32)
	rx0 := max(0, minX-pad)
	ry0 := max(0, minY-pad)
	rx1 := min(w-1, maxX+pad)
	ry1 := min(h-1, maxY+pad)
	rw := rx1 - rx0 + 1
	rh := ry1 - ry0 + 1
	n := rw * rh

	const (
		stateKnown   uint8 = 0
		stateBand    uint8 = 1
		stateUnknown uint8 = 2
		infT               = float32(1e6)
	)

	flags := make([]uint8, n)
	dist := make([]float32, n)
	for ly := 0; ly < rh; ly++ {
		gy := ry0 + ly
		mRow := gy * w
		lRow := ly * rw
		for lx := 0; lx < rw; lx++ {
			gx := rx0 + lx
			if mask[mRow+gx] > 127 {
				flags[lRow+lx] = stateUnknown
				dist[lRow+lx] = infT
			} else {
				flags[lRow+lx] = stateKnown
				dist[lRow+lx] = 0
			}
		}
	}

	var pq fmmMinHeap
	dirs := [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}}
	for ly := 0; ly < rh; ly++ {
		lRow := ly * rw
		for lx := 0; lx < rw; lx++ {
			idx := lRow + lx
			if flags[idx] != stateUnknown {
				continue
			}
			touchesKnown := false
			for _, d := range dirs {
				nx, ny := lx+d[0], ly+d[1]
				if nx >= 0 && nx < rw && ny >= 0 && ny < rh && flags[ny*rw+nx] == stateKnown {
					touchesKnown = true
					break
				}
			}
			if touchesKnown {
				flags[idx] = stateBand
				dist[idx] = 1
				pq = append(pq, fmmNode{idx: idx, t: 1})
			}
		}
	}
	heap.Init(&pq)

	solveEikonal := func(lx, ly int) float32 {
		tLeft, tRight := infT, infT
		tUp, tDown := infT, infT
		if lx > 0 && flags[ly*rw+lx-1] == stateKnown {
			tLeft = dist[ly*rw+lx-1]
		}
		if lx+1 < rw && flags[ly*rw+lx+1] == stateKnown {
			tRight = dist[ly*rw+lx+1]
		}
		if ly > 0 && flags[(ly-1)*rw+lx] == stateKnown {
			tUp = dist[(ly-1)*rw+lx]
		}
		if ly+1 < rh && flags[(ly+1)*rw+lx] == stateKnown {
			tDown = dist[(ly+1)*rw+lx]
		}
		tx := min(tLeft, tRight)
		ty := min(tUp, tDown)
		if tx >= infT && ty >= infT {
			return infT
		}
		if tx >= infT {
			return ty + 1
		}
		if ty >= infT {
			return tx + 1
		}
		diff := tx - ty
		if diff < 0 {
			diff = -diff
		}
		if diff >= 1 {
			return min(tx, ty) + 1
		}
		return 0.5 * (tx + ty + float32(math.Sqrt(float64(2.0-diff*diff))))
	}

	rSq := radius * radius
	pops := 0
	for pq.Len() > 0 {
		if pops&255 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		pops++
		cur := heap.Pop(&pq).(fmmNode)
		idx := cur.idx
		if flags[idx] == stateKnown {
			continue
		}
		flags[idx] = stateKnown
		lx := idx % rw
		ly := idx / rw
		gx := rx0 + lx
		gy := ry0 + ly

		// Compute local gradient of T at (lx, ly).
		var gradTx, gradTy float64
		if lx > 0 && lx+1 < rw && flags[ly*rw+lx-1] == stateKnown && flags[ly*rw+lx+1] == stateKnown {
			gradTx = float64(dist[ly*rw+lx+1]-dist[ly*rw+lx-1]) * 0.5
		} else if lx > 0 && flags[ly*rw+lx-1] == stateKnown {
			gradTx = float64(dist[idx] - dist[ly*rw+lx-1])
		} else if lx+1 < rw && flags[ly*rw+lx+1] == stateKnown {
			gradTx = float64(dist[ly*rw+lx+1] - dist[idx])
		}
		if ly > 0 && ly+1 < rh && flags[(ly-1)*rw+lx] == stateKnown && flags[(ly+1)*rw+lx] == stateKnown {
			gradTy = float64(dist[(ly+1)*rw+lx]-dist[(ly-1)*rw+lx]) * 0.5
		} else if ly > 0 && flags[(ly-1)*rw+lx] == stateKnown {
			gradTy = float64(dist[idx] - dist[(ly-1)*rw+lx])
		} else if ly+1 < rh && flags[(ly+1)*rw+lx] == stateKnown {
			gradTy = float64(dist[(ly+1)*rw+lx] - dist[idx])
		}

		var sumW, sumR, sumG, sumB, sumA float64
		ky0 := max(0, ly-radius)
		ky1 := min(rh-1, ly+radius)
		kx0 := max(0, lx-radius)
		kx1 := min(rw-1, lx+radius)
		tCur := float64(dist[idx])

		for ky := ky0; ky <= ky1; ky++ {
			dy := ky - ly
			dy2 := dy * dy
			kRow := ky * rw
			gky := ry0 + ky
			for kx := kx0; kx <= kx1; kx++ {
				dx := kx - lx
				d2 := dx*dx + dy2
				if d2 == 0 || d2 > rSq {
					continue
				}
				kIdx := kRow + kx
				if flags[kIdx] != stateKnown {
					continue
				}
				gkx := rx0 + kx
				lenR := math.Sqrt(float64(d2))
				rx := float64(lx - kx)
				ry := float64(ly - ky)
				dir := math.Abs(rx*gradTx+ry*gradTy) / lenR
				if dir < 1e-3 {
					dir = 1e-3
				}
				dstW := 1.0 / (float64(d2) * lenR)
				levW := 1.0 / (1.0 + math.Abs(float64(dist[kIdx])-tCur))
				weight := dir * dstW * levW

				pOff := gky*dst.Stride + gkx*4
				pr := float64(dst.Pix[pOff])
				pg := float64(dst.Pix[pOff+1])
				pb := float64(dst.Pix[pOff+2])
				pa := float64(dst.Pix[pOff+3])

				// First-order gradient transport where opposite neighbor is also known (clamped to prevent ringing).
				if kx > 0 && kx+1 < rw && flags[kRow+kx-1] == stateKnown && flags[kRow+kx+1] == stateKnown {
					oL := gky*dst.Stride + (gkx-1)*4
					oR := gky*dst.Stride + (gkx+1)*4
					pr += clampFloatRange(rx*0.15*(float64(dst.Pix[oR])-float64(dst.Pix[oL])), -12, 12)
					pg += clampFloatRange(rx*0.15*(float64(dst.Pix[oR+1])-float64(dst.Pix[oL+1])), -12, 12)
					pb += clampFloatRange(rx*0.15*(float64(dst.Pix[oR+2])-float64(dst.Pix[oL+2])), -12, 12)
				}
				if ky > 0 && ky+1 < rh && flags[(ky-1)*rw+kx] == stateKnown && flags[(ky+1)*rw+kx] == stateKnown {
					oU := (gky-1)*dst.Stride + gkx*4
					oD := (gky+1)*dst.Stride + gkx*4
					pr += clampFloatRange(ry*0.15*(float64(dst.Pix[oD])-float64(dst.Pix[oU])), -12, 12)
					pg += clampFloatRange(ry*0.15*(float64(dst.Pix[oD+1])-float64(dst.Pix[oU+1])), -12, 12)
					pb += clampFloatRange(ry*0.15*(float64(dst.Pix[oD+2])-float64(dst.Pix[oU+2])), -12, 12)
				}

				sumW += weight
				sumR += weight * clampFloat255(pr)
				sumG += weight * clampFloat255(pg)
				sumB += weight * clampFloat255(pb)
				sumA += weight * pa
			}
		}

		if sumW > 0 {
			outOff := gy*dst.Stride + gx*4
			dst.Pix[outOff] = uint8(math.Round(sumR / sumW))
			dst.Pix[outOff+1] = uint8(math.Round(sumG / sumW))
			dst.Pix[outOff+2] = uint8(math.Round(sumB / sumW))
			dst.Pix[outOff+3] = uint8(math.Round(sumA / sumW))
		}

		for _, d := range dirs {
			nx, ny := lx+d[0], ly+d[1]
			if nx < 0 || nx >= rw || ny < 0 || ny >= rh {
				continue
			}
			nIdx := ny*rw + nx
			if flags[nIdx] == stateKnown {
				continue
			}
			nt := solveEikonal(nx, ny)
			if nt < dist[nIdx] {
				dist[nIdx] = nt
				if flags[nIdx] == stateUnknown {
					flags[nIdx] = stateBand
				}
				heap.Push(&pq, fmmNode{idx: nIdx, t: dist[nIdx]})
			}
		}
	}

	return dst, nil
}

// InpaintPatchMatch removes masked objects using multi-scale PatchMatch texture synthesis
// seeded by Telea Fast Marching, leaving all unmasked pixels untouched.
func InpaintPatchMatch(ctx context.Context, src image.Image, mask []uint8, patchRadius int) (*image.NRGBA, error) {
	if src == nil {
		return nil, ErrEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if patchRadius <= 0 {
		patchRadius = 3
	}
	if patchRadius > 6 {
		patchRadius = 6
	}

	// Seed with Telea for strong structural initialization.
	teleaImg, err := InpaintTelea(ctx, src, mask, 5)
	if err != nil {
		return nil, err
	}
	w, h := teleaImg.Bounds().Dx(), teleaImg.Bounds().Dy()
	minX, minY, maxX, maxY, ok := maskBoundingBox(mask, w, h)
	if !ok {
		return nil, ErrEmptyMask
	}

	pad := max(max(maxX-minX+1, maxY-minY+1)/2+patchRadius*4, 48)
	rx0 := max(0, minX-pad)
	ry0 := max(0, minY-pad)
	rx1 := min(w-1, maxX+pad)
	ry1 := min(h-1, maxY+pad)
	rw := rx1 - rx0 + 1
	rh := ry1 - ry0 + 1

	// Collect valid source patch centers inside ROI (no masked pixel in (2r+1)^2 window).
	validSrc := make([]bool, rw*rh)
	var srcCenters []int
	for ly := patchRadius; ly < rh-patchRadius; ly++ {
		if ly&31 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		gy := ry0 + ly
		for lx := patchRadius; lx < rw-patchRadius; lx++ {
			gx := rx0 + lx
			clean := true
			for dy := -patchRadius; dy <= patchRadius && clean; dy++ {
				mRow := (gy + dy) * w
				for dx := -patchRadius; dx <= patchRadius; dx++ {
					if mask[mRow+gx+dx] > 127 {
						clean = false
						break
					}
				}
			}
			if clean {
				idx := ly*rw + lx
				validSrc[idx] = true
				srcCenters = append(srcCenters, idx)
			}
		}
	}
	if len(srcCenters) == 0 {
		return teleaImg, nil
	}

	work := imageToNRGBACopy(teleaImg)
	nnf := make([]int, rw*rh)
	nnfErr := make([]int64, rw*rh)
	rng := rand.New(rand.NewPCG(uint64(w)*73856093^uint64(h)*19349663, 0x9e3779b97f4a7c15))

	var holePixels []int
	for ly := patchRadius; ly < rh-patchRadius; ly++ {
		gy := ry0 + ly
		mRow := gy * w
		for lx := patchRadius; lx < rw-patchRadius; lx++ {
			if mask[mRow+rx0+lx] > 127 {
				idx := ly*rw + lx
				holePixels = append(holePixels, idx)
				pick := srcCenters[rng.IntN(len(srcCenters))]
				nnf[idx] = pick
			}
		}
	}
	if len(holePixels) == 0 {
		return teleaImg, nil
	}

	patchSSD := func(ax, ay, bx, by int) int64 {
		var sum int64
		for dy := -patchRadius; dy <= patchRadius; dy++ {
			aRow := (ry0+ay+dy)*work.Stride + (rx0+ax)*4
			bRow := (ry0+by+dy)*work.Stride + (rx0+bx)*4
			for dx := -patchRadius; dx <= patchRadius; dx++ {
				ao := aRow + dx*4
				bo := bRow + dx*4
				dr := int64(work.Pix[ao]) - int64(work.Pix[bo])
				dg := int64(work.Pix[ao+1]) - int64(work.Pix[bo+1])
				db := int64(work.Pix[ao+2]) - int64(work.Pix[bo+2])
				sum += dr*dr + dg*dg + db*db
			}
		}
		return sum
	}

	for _, idx := range holePixels {
		lx, ly := idx%rw, idx/rw
		p := nnf[idx]
		nnfErr[idx] = patchSSD(lx, ly, p%rw, p/rw)
	}

	maxWindow := max(rw, rh)
	for iter := 0; iter < 5; iter++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if iter > 0 {
			for _, idx := range holePixels {
				lx, ly := idx%rw, idx/rw
				p := nnf[idx]
				nnfErr[idx] = patchSSD(lx, ly, p%rw, p/rw)
			}
		}
		start, end, step := 0, len(holePixels), 1
		if iter%2 == 1 {
			start, end, step = len(holePixels)-1, -1, -1
		}
		for i := start; i != end; i += step {
			if i&511 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			idx := holePixels[i]
			lx, ly := idx%rw, idx/rw
			best := nnf[idx]
			bestErr := nnfErr[idx]

			// Propagation from causal neighbors.
			for _, d := range [2][2]int{{-step, 0}, {0, -step}} {
				nx, ny := lx+d[0], ly+d[1]
				if nx < patchRadius || nx >= rw-patchRadius || ny < patchRadius || ny >= rh-patchRadius {
					continue
				}
				nIdx := ny*rw + nx
				if mask[(ry0+ny)*w+(rx0+nx)] <= 127 {
					continue
				}
				np := nnf[nIdx]
				candX := np%rw - d[0]
				candY := np/rw - d[1]
				if candX >= patchRadius && candX < rw-patchRadius && candY >= patchRadius && candY < rh-patchRadius {
					cIdx := candY*rw + candX
					if validSrc[cIdx] {
						if errVal := patchSSD(lx, ly, candX, candY); errVal < bestErr {
							bestErr = errVal
							best = cIdx
						}
					}
				}
			}

			// Random search with exponential radius decay.
			for rad := maxWindow / 2; rad >= 1; rad /= 2 {
				bx, by := best%rw, best/rw
				cx := clampIntLocal(bx+rng.IntN(2*rad+1)-rad, patchRadius, rw-patchRadius-1)
				cy := clampIntLocal(by+rng.IntN(2*rad+1)-rad, patchRadius, rh-patchRadius-1)
				cIdx := cy*rw + cx
				if validSrc[cIdx] {
					if errVal := patchSSD(lx, ly, cx, cy); errVal < bestErr {
						bestErr = errVal
						best = cIdx
					}
				}
			}

			nnf[idx] = best
			nnfErr[idx] = bestErr
		}

		// Reconstruct hole pixels from matched source centers.
		for _, idx := range holePixels {
			lx, ly := idx%rw, idx/rw
			p := nnf[idx]
			px, py := p%rw, p/rw
			gx, gy := rx0+lx, ry0+ly
			sgx, sgy := rx0+px, ry0+py
			dstOff := gy*work.Stride + gx*4
			srcOff := sgy*work.Stride + sgx*4
			work.Pix[dstOff] = work.Pix[srcOff]
			work.Pix[dstOff+1] = work.Pix[srcOff+1]
			work.Pix[dstOff+2] = work.Pix[srcOff+2]
			work.Pix[dstOff+3] = work.Pix[srcOff+3]
		}
	}

	// Copy only masked pixels back onto a clean copy of src (unmasked pixels remain bit-exact).
	out := imageToNRGBACopy(src)
	for ly := 0; ly < rh; ly++ {
		gy := ry0 + ly
		mRow := gy * w
		dstRow := gy * out.Stride
		wrkRow := gy * work.Stride
		for lx := 0; lx < rw; lx++ {
			gx := rx0 + lx
			if mask[mRow+gx] > 127 {
				do := dstRow + gx*4
				wo := wrkRow + gx*4
				out.Pix[do] = work.Pix[wo]
				out.Pix[do+1] = work.Pix[wo+1]
				out.Pix[do+2] = work.Pix[wo+2]
				out.Pix[do+3] = work.Pix[wo+3]
			}
		}
	}
	return out, nil
}

func clampFloat255(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func clampIntLocal(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
