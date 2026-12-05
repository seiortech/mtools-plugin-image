package imgproc

import (
	"image"
	"image/color"
	"math"
	"strings"
	"sync"

	"github.com/disintegration/imaging"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var (
	fontsOnce sync.Once
	fontCache map[FontStyle]*opentype.Font
)

func getEmbeddedFont(style FontStyle) *opentype.Font {
	fontsOnce.Do(func() {
		fontCache = make(map[FontStyle]*opentype.Font, 4)
		load := func(st FontStyle, ttf []byte) {
			if f, err := opentype.Parse(ttf); err == nil {
				fontCache[st] = f
			}
		}
		load(FontSans, goregular.TTF)
		load(FontBold, gobold.TTF)
		load(FontItalic, goitalic.TTF)
		load(FontMono, gomono.TTF)
	})
	if f := fontCache[style]; f != nil {
		return f
	}
	return fontCache[FontSans]
}

// RenderTextOp renders word-wrapped vector text (with optional caption box and outline)
// onto dst inside op.Rect using embedded Go TrueType fonts.
func RenderTextOp(dst *image.NRGBA, op TextOp) {
	if dst == nil || strings.TrimSpace(op.Text) == "" {
		return
	}
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return
	}

	fgCol, err := ParseHexColor(op.ColorHex)
	if err != nil {
		fgCol = color.RGBA{R: 255, G: 255, B: 255, A: 255}
	}
	opacity := op.Opacity
	if opacity <= 0 {
		opacity = 1.0
	} else if opacity > 1.0 {
		opacity = 1.0
	}

	rect := op.Rect.Clamp()
	if rect.W <= 0.01 {
		rect.W = 0.5
	}
	if rect.H <= 0.01 {
		rect.H = 0.2
	}
	rx := int(math.Round(rect.X * float64(w)))
	ry := int(math.Round(rect.Y * float64(h)))
	rw := max(16, int(math.Round(rect.W*float64(w))))
	rh := max(16, int(math.Round(rect.H*float64(h))))

	fontSize := op.FontSizeFrac * float64(min(w, h))
	if fontSize < 10 {
		fontSize = 10
	} else if fontSize > 512 {
		fontSize = 512
	}

	parsedFont := getEmbeddedFont(op.FontStyle)
	if parsedFont == nil {
		return
	}
	face, err := opentype.NewFace(parsedFont, &opentype.FaceOptions{
		Size:    fontSize,
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return
	}
	defer face.Close()

	pad := max(4, int(math.Round(fontSize*0.25)))
	maxLineW := max(16, rw-2*pad)
	lines := wrapTextLines(face, op.Text, maxLineW)
	metrics := face.Metrics()
	lineH := max(1, (metrics.Height).Ceil())
	ascent := (metrics.Ascent).Ceil()

	layerW := min(w, max(rw, maxLineW+2*pad))
	layerH := min(h, max(rh, len(lines)*lineH+2*pad))
	layer := image.NewNRGBA(image.Rect(0, 0, layerW, layerH))

	if op.BgColorHex != "" {
		if bgCol, berr := ParseHexColor(op.BgColorHex); berr == nil {
			fillRectNRGBA(layer, 0, 0, layerW, layerH, bgCol)
		}
	}

	var outlineCol color.RGBA
	hasOutline := false
	if op.OutlineColorHex != "" {
		if oc, oerr := ParseHexColor(op.OutlineColorHex); oerr == nil {
			outlineCol = oc
			hasOutline = true
		}
	}

	textMask := image.NewAlpha(image.Rect(0, 0, layerW, layerH))
	d := font.Drawer{Dst: textMask, Face: face, Src: image.Opaque}
	for i, line := range lines {
		baseline := pad + i*lineH + ascent
		if baseline > layerH+ascent {
			break
		}
		d.Dot = fixed.P(pad, baseline)
		d.DrawString(line)
	}

	if hasOutline {
		outlineRadius := max(1, min(int(math.Round(fontSize*0.06)), 24))
		r2 := outlineRadius * outlineRadius
		outMask := make([]uint8, layerW*layerH)
		for y := 0; y < layerH; y++ {
			for x := 0; x < layerW; x++ {
				a := textMask.AlphaAt(x, y).A
				if a == 0 {
					continue
				}
				y0, y1 := max(0, y-outlineRadius), min(layerH-1, y+outlineRadius)
				x0, x1 := max(0, x-outlineRadius), min(layerW-1, x+outlineRadius)
				for ny := y0; ny <= y1; ny++ {
					dy := ny - y
					dy2 := dy * dy
					row := ny * layerW
					for nx := x0; nx <= x1; nx++ {
						dx := nx - x
						if dx*dx+dy2 <= r2 && a > outMask[row+nx] {
							outMask[row+nx] = a
						}
					}
				}
			}
		}
		for y := 0; y < layerH; y++ {
			row := y * layerW
			for x := 0; x < layerW; x++ {
				if ma := outMask[row+x]; ma > 0 {
					blendPixelNRGBA(layer, x, y, outlineCol, float64(ma)/255.0)
				}
			}
		}
	}

	for y := 0; y < layerH; y++ {
		for x := 0; x < layerW; x++ {
			if ma := textMask.AlphaAt(x, y).A; ma > 0 {
				blendPixelNRGBA(layer, x, y, fgCol, float64(ma)/255.0)
			}
		}
	}

	compositeLayerOver(dst, layer, rx, ry, opacity)
}

func wrapTextLines(face font.Face, text string, maxW int) []string {
	var out []string
	for _, para := range strings.Split(text, "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		// Split preserving whitespace tokens for monospace fidelity, with rune-level wrap for long/CJK runs.
		tokens := splitPreservingSpaces(para)
		cur := ""
		for _, tok := range tokens {
			if cur == "" {
				if font.MeasureString(face, tok).Ceil() <= maxW {
					cur = tok
				} else {
					parts := wrapRunes(face, tok, maxW)
					out = append(out, parts[:len(parts)-1]...)
					cur = parts[len(parts)-1]
				}
				continue
			}
			cand := cur + tok
			if font.MeasureString(face, cand).Ceil() <= maxW {
				cur = cand
			} else {
				out = append(out, strings.TrimRight(cur, " \t"))
				trimmed := strings.TrimLeft(tok, " \t")
				if trimmed == "" {
					cur = ""
				} else if font.MeasureString(face, trimmed).Ceil() <= maxW {
					cur = trimmed
				} else {
					parts := wrapRunes(face, trimmed, maxW)
					out = append(out, parts[:len(parts)-1]...)
					cur = parts[len(parts)-1]
				}
			}
		}
		if cur != "" {
			out = append(out, cur)
		}
	}
	return out
}

func splitPreservingSpaces(s string) []string {
	var tokens []string
	start := 0
	inSpace := false
	for i, r := range s {
		sp := r == ' ' || r == '\t'
		if i == 0 {
			inSpace = sp
			continue
		}
		if sp != inSpace {
			tokens = append(tokens, s[start:i])
			start = i
			inSpace = sp
		}
	}
	tokens = append(tokens, s[start:])
	return tokens
}

func wrapRunes(face font.Face, s string, maxW int) []string {
	var lines []string
	cur := ""
	for _, r := range s {
		cand := cur + string(r)
		if cur != "" && font.MeasureString(face, cand).Ceil() > maxW {
			lines = append(lines, cur)
			cur = string(r)
		} else {
			cur = cand
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

func fillRectNRGBA(dst *image.NRGBA, x0, y0, w, h int, c color.RGBA) {
	b := dst.Bounds()
	x1 := min(b.Dx(), x0+w)
	y1 := min(b.Dy(), y0+h)
	x0 = max(0, x0)
	y0 = max(0, y0)
	for y := y0; y < y1; y++ {
		row := y * dst.Stride
		for x := x0; x < x1; x++ {
			o := row + x*4
			dst.Pix[o] = c.R
			dst.Pix[o+1] = c.G
			dst.Pix[o+2] = c.B
			dst.Pix[o+3] = c.A
		}
	}
}

func compositeLayerOver(dst, layer *image.NRGBA, ox, oy int, opacity float64) {
	db := dst.Bounds()
	lb := layer.Bounds()
	dw, dh := db.Dx(), db.Dy()
	lw, lh := lb.Dx(), lb.Dy()
	for ly := 0; ly < lh; ly++ {
		gy := oy + ly
		if gy < 0 || gy >= dh {
			continue
		}
		dRow := gy * dst.Stride
		lRow := ly * layer.Stride
		for lx := 0; lx < lw; lx++ {
			gx := ox + lx
			if gx < 0 || gx >= dw {
				continue
			}
			lo := lRow + lx*4
			sa := (float64(layer.Pix[lo+3]) / 255.0) * opacity
			if sa <= 0.001 {
				continue
			}
			do := dRow + gx*4
			da := float64(dst.Pix[do+3]) / 255.0
			outA := sa + da*(1.0-sa)
			if outA <= 1e-6 {
				continue
			}
			invSA := 1.0 - sa
			dst.Pix[do] = uint8(clampFloat255((float64(layer.Pix[lo])*sa + float64(dst.Pix[do])*da*invSA) / outA))
			dst.Pix[do+1] = uint8(clampFloat255((float64(layer.Pix[lo+1])*sa + float64(dst.Pix[do+1])*da*invSA) / outA))
			dst.Pix[do+2] = uint8(clampFloat255((float64(layer.Pix[lo+2])*sa + float64(dst.Pix[do+2])*da*invSA) / outA))
			dst.Pix[do+3] = uint8(clampFloat255(outA * 255.0))
		}
	}
}

// ApplyWatermark stamps a text or logo PNG watermark onto dst at an anchor or tiled grid.
func ApplyWatermark(dst *image.NRGBA, wm WatermarkSpec) error {
	if dst == nil || !wm.Enabled {
		return nil
	}
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}

	opacity := wm.Opacity
	if opacity <= 0 {
		opacity = 0.45
	} else if opacity > 1.0 {
		opacity = 1.0
	}
	scale := wm.Scale
	if scale <= 0 {
		scale = 0.12
	} else if scale > 0.6 {
		scale = 0.6
	}

	var stamp *image.NRGBA
	if wm.Kind == "logo" && strings.TrimSpace(wm.LogoPath) != "" {
		logoImg, _, err := DecodeImage(wm.LogoPath, 0, 0)
		if err != nil {
			return err
		}
		targetSide := max(16, int(math.Round(float64(min(w, h))*scale*2.0)))
		stamp = imaging.Fit(logoImg, targetSide, targetSide, imaging.Lanczos)
	} else {
		txt := strings.TrimSpace(wm.Text)
		if txt == "" {
			return nil
		}
		fontSize := max(12.0, float64(min(w, h))*scale*0.45)
		parsedFont := getEmbeddedFont(FontBold)
		if parsedFont == nil {
			return nil
		}
		face, err := opentype.NewFace(parsedFont, &opentype.FaceOptions{
			Size:    fontSize,
			DPI:     72,
			Hinting: font.HintingFull,
		})
		if err != nil {
			return err
		}
		defer face.Close()

		col, cerr := ParseHexColor(wm.ColorHex)
		if cerr != nil {
			col = color.RGBA{R: 255, G: 255, B: 255, A: 255}
		}
		adv := font.MeasureString(face, txt).Ceil()
		metrics := face.Metrics()
		lh := max(1, metrics.Height.Ceil())
		pad := max(6, int(math.Round(fontSize*0.25)))
		stamp = image.NewNRGBA(image.Rect(0, 0, adv+2*pad, lh+2*pad))
		d := font.Drawer{
			Dst:  stamp,
			Src:  image.NewUniform(col),
			Face: face,
			Dot:  fixed.P(pad, pad+metrics.Ascent.Ceil()),
		}
		d.DrawString(txt)
	}

	sw, sh := stamp.Bounds().Dx(), stamp.Bounds().Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}

	if wm.Placement == "tiled" {
		angle := wm.AngleDeg
		if angle == 0 {
			angle = -30
		}
		rotStamp := imaging.Rotate(stamp, -angle, color.NRGBA{0, 0, 0, 0})
		rsw, rsh := rotStamp.Bounds().Dx(), rotStamp.Bounds().Dy()
		stepX := max(rsw+max(24, w/10), 48)
		stepY := max(rsh+max(24, h/10), 48)
		for y := -rsh / 2; y < h; y += stepY {
			for x := -rsw / 2; x < w; x += stepX {
				compositeLayerOver(dst, rotStamp, x, y, opacity)
			}
		}
		return nil
	}

	marginX := max(12, int(math.Round(float64(w)*0.03)))
	marginY := max(12, int(math.Round(float64(h)*0.03)))
	var ox, oy int
	switch wm.Placement {
	case "tl":
		ox, oy = marginX, marginY
	case "tr":
		ox, oy = w-sw-marginX, marginY
	case "bl":
		ox, oy = marginX, h-sh-marginY
	case "center":
		ox, oy = (w-sw)/2, (h-sh)/2
	default: // "br"
		ox, oy = w-sw-marginX, h-sh-marginY
	}
	compositeLayerOver(dst, stamp, ox, oy, opacity)
	return nil
}
