package imgproc

import (
	"context"
	"image"
	"image/color"
	"math"
)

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

	dst := image.NewNRGBA(image.Rect(0, 0, w, h))

	switch spec.Mode {
	case BGRemovePaperLuminance:
		thresh := 1.0 - float64(tol)/140.0
		if thresh < 0.35 {
			thresh = 0.35
		}
		if thresh > 0.96 {
			thresh = 0.96
		}
		for y := 0; y < h; y++ {
			if y&63 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			for x := 0; x < w; x++ {
				r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
				if a == 0 {
					continue
				}
				rf := float64(r) / float64(a)
				gf := float64(g) / float64(a)
				bf := float64(bl) / float64(a)
				lum := 0.299*rf + 0.587*gf + 0.114*bf
				if lum >= thresh {
					continue
				}
				alpha := math.Pow((thresh-lum)/thresh, 0.7)
				if alpha > 1 {
					alpha = 1
				}
				dst.SetNRGBA(x, y, color.NRGBA{
					R: uint8(math.Round(rf * 255)),
					G: uint8(math.Round(gf * 255)),
					B: uint8(math.Round(bf * 255)),
					A: uint8(math.Round(alpha * float64(a>>8))),
				})
			}
		}
		return dst, nil

	case BGRemoveColorKey:
		kr, kg, kb := float64(spec.KeyR), float64(spec.KeyG), float64(spec.KeyB)
		for y := 0; y < h; y++ {
			if y&63 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			for x := 0; x < w; x++ {
				nrgba := toNRGBA(src.At(b.Min.X+x, b.Min.Y+y))
				if nrgba.A == 0 {
					continue
				}
				d := rgbDist(float64(nrgba.R), float64(nrgba.G), float64(nrgba.B), kr, kg, kb)
				if d <= maxDist {
					nrgba.A = 0
				} else if feather > 0 && d < maxDist+feather {
					ratio := (d - maxDist) / feather
					nrgba.A = uint8(math.Round(float64(nrgba.A) * ratio))
				}
				dst.SetNRGBA(x, y, nrgba)
			}
		}
		return dst, nil

	default: // BGRemoveCornerFlood
		// Sample average color across the 4 image corners.
		corners := [][2]int{{0, 0}, {w - 1, 0}, {0, h - 1}, {w - 1, h - 1}}
		var sumR, sumG, sumB float64
		for _, pt := range corners {
			c := toNRGBA(src.At(b.Min.X+pt[0], b.Min.Y+pt[1]))
			sumR += float64(c.R)
			sumG += float64(c.G)
			sumB += float64(c.B)
		}
		bgR, bgG, bgB := sumR/4.0, sumG/4.0, sumB/4.0

		// Copy source into dst first.
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.SetNRGBA(x, y, toNRGBA(src.At(b.Min.X+x, b.Min.Y+y)))
			}
		}

		// BFS flood fill from all 4 borders.
		visited := make([]bool, w*h)
		bgMask := make([]bool, w*h)
		queue := make([][2]int, 0, 2*(w+h))
		enqueue := func(x, y int) {
			idx := y*w + x
			if visited[idx] {
				return
			}
			visited[idx] = true
			px := dst.NRGBAAt(x, y)
			if px.A == 0 || rgbDist(float64(px.R), float64(px.G), float64(px.B), bgR, bgG, bgB) <= maxDist {
				bgMask[idx] = true
				queue = append(queue, [2]int{x, y})
			}
		}
		for x := 0; x < w; x++ {
			enqueue(x, 0)
			enqueue(x, h-1)
		}
		for y := 1; y < h-1; y++ {
			enqueue(0, y)
			enqueue(w-1, y)
		}

		dirs := [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}}
		for head := 0; head < len(queue); head++ {
			if head&4095 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			cur := queue[head]
			for _, d := range dirs {
				nx, ny := cur[0]+d[0], cur[1]+d[1]
				if nx >= 0 && nx < w && ny >= 0 && ny < h {
					enqueue(nx, ny)
				}
			}
		}

		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				idx := y*w + x
				if bgMask[idx] {
					dst.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
					continue
				}
				if feather > 0 && touchesBG(bgMask, w, h, x, y) {
					px := dst.NRGBAAt(x, y)
					d := rgbDist(float64(px.R), float64(px.G), float64(px.B), bgR, bgG, bgB)
					if d < maxDist+feather {
						ratio := max(0, (d-maxDist)/feather)
						px.A = uint8(math.Round(float64(px.A) * ratio))
						dst.SetNRGBA(x, y, px)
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

func touchesBG(mask []bool, w, h, x, y int) bool {
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			nx, ny := x+dx, y+dy
			if nx >= 0 && nx < w && ny >= 0 && ny < h && mask[ny*w+nx] {
				return true
			}
		}
	}
	return false
}

func toNRGBA(c color.Color) color.NRGBA {
	return color.NRGBAModel.Convert(c).(color.NRGBA)
}

func rgbDist(r1, g1, b1, r2, g2, b2 float64) float64 {
	dr, dg, db := r1-r2, g1-g2, b1-b2
	return math.Sqrt(dr*dr + dg*dg + db*db)
}
