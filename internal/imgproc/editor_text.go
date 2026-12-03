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

	d := font.Drawer{Dst: layer, Face: face}
	outlineRadius := max(1, int(math.Round(fontSize*0.06)))
	for i, line := range lines {
		baseline := pad + i*lineH + ascent
		if baseline > layerH+ascent {
			break
		}
		if hasOutline {
			d.Src = image.NewUniform(outlineCol)
			for oy := -outlineRadius; oy <= outlineRadius; oy++ {
				for ox := -outlineRadius; ox <= outlineRadius; ox++ {
					if ox == 0 && oy == 0 {
						continue
					}
					d.Dot = fixed.P(pad+ox, baseline+oy)
					d.DrawString(line)
				}
			}
		}
		d.Src = image.NewUniform(fgCol)
		d.Dot = fixed.P(pad, baseline)
		d.DrawString(line)
	}

	compositeLayerOver(dst, layer, rx, ry, opacity)
}

func wrapTextLines(face font.Face, text string, maxW int) []string {
	var out []string
	for _, para := range strings.Split(text, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		cur := words[0]
		for _, w := range words[1:] {
			cand := cur + " " + w
			if font.MeasureString(face, cand).Ceil() <= maxW {
				cur = cand
			} else {
				out = append(out, cur)
				cur = w
			}
		}
		out = append(out, cur)
	}
	return out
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
