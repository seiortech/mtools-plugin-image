package imgproc

import (
	"context"
	"image"
	"strings"

	"github.com/disintegration/imaging"
)

// PromptEditRequest describes a single prompt-based image edit invocation.
type PromptEditRequest struct {
	Profile        AIModelProfile
	Source         *image.NRGBA
	Mask           []uint8 // nil = whole image; otherwise w*h where >0 = edit, 0 = keep
	FeatherPx      int
	Prompt         string
	NegativePrompt string
	Strength       float64 // 0.1..1.0
	Steps          int
	Seed           int64
	SDCLIPath      string
	SharedToolsDir string
	DataDir        string
}

// PromptEditResult holds the raw generated image from an AI engine.
type PromptEditResult struct {
	Image *image.NRGBA
}

// PromptEditEngine executes a prompt-based image edit.
type PromptEditEngine interface {
	Edit(ctx context.Context, req PromptEditRequest, progress func(done, total float64, msg string)) (PromptEditResult, error)
}

// RunPromptEdit validates the request and dispatches to the API or Local engine.
func RunPromptEdit(ctx context.Context, req PromptEditRequest, progress func(done, total float64, msg string)) (PromptEditResult, error) {
	if err := ctx.Err(); err != nil {
		return PromptEditResult{}, err
	}
	if req.Source == nil {
		return PromptEditResult{}, ErrEmptyInput
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return PromptEditResult{}, ErrEmptyPrompt
	}
	switch strings.ToLower(strings.TrimSpace(req.Profile.Mode)) {
	case "api":
		return NewAPIPromptEngine(nil).Edit(ctx, req, progress)
	case "local":
		return NewLocalSDPromptEngine().Edit(ctx, req, progress)
	default:
		return PromptEditResult{}, ErrMissingAIProfile
	}
}

// CompositePromptResult resizes generated to match base's bounds and, when mask is non-nil,
// blends generated pixels onto base using a feathered mask so unmasked pixels stay untouched.
func CompositePromptResult(base *image.NRGBA, generated image.Image, mask []uint8, featherPx int) *image.NRGBA {
	if base == nil {
		return nil
	}
	if generated == nil {
		return imageToNRGBACopy(base)
	}
	bw, bh := base.Bounds().Dx(), base.Bounds().Dy()
	if bw <= 0 || bh <= 0 {
		return imageToNRGBACopy(base)
	}

	genNRGBA := imageToNRGBACopy(generated)
	if genNRGBA.Bounds().Dx() != bw || genNRGBA.Bounds().Dy() != bh {
		genNRGBA = imaging.Resize(genNRGBA, bw, bh, imaging.Lanczos)
	}

	if len(mask) != bw*bh {
		return genNRGBA
	}

	alphaMask := featherBinaryMask(mask, bw, bh, clampIntLocal(featherPx, 0, 32))
	out := imageToNRGBACopy(base)
	for y := 0; y < bh; y++ {
		outRow := y * out.Stride
		genRow := y * genNRGBA.Stride
		mRow := y * bw
		for x := 0; x < bw; x++ {
			a := int(alphaMask[mRow+x])
			if a == 0 {
				continue
			}
			oo := outRow + x*4
			goff := genRow + x*4
			if a == 255 {
				out.Pix[oo] = genNRGBA.Pix[goff]
				out.Pix[oo+1] = genNRGBA.Pix[goff+1]
				out.Pix[oo+2] = genNRGBA.Pix[goff+2]
				out.Pix[oo+3] = genNRGBA.Pix[goff+3]
				continue
			}
			inv := 255 - a
			out.Pix[oo] = uint8((int(genNRGBA.Pix[goff])*a + int(out.Pix[oo])*inv + 127) / 255)
			out.Pix[oo+1] = uint8((int(genNRGBA.Pix[goff+1])*a + int(out.Pix[oo+1])*inv + 127) / 255)
			out.Pix[oo+2] = uint8((int(genNRGBA.Pix[goff+2])*a + int(out.Pix[oo+2])*inv + 127) / 255)
			out.Pix[oo+3] = uint8((int(genNRGBA.Pix[goff+3])*a + int(out.Pix[oo+3])*inv + 127) / 255)
		}
	}
	return out
}

func featherBinaryMask(mask []uint8, w, h, radius int) []uint8 {
	out := make([]uint8, w*h)
	for i, v := range mask {
		if v > 0 {
			out[i] = 255
		}
	}
	if radius <= 0 || w <= 0 || h <= 0 {
		return out
	}

	tmp := make([]uint8, w*h)
	// Horizontal separable box blur
	for y := 0; y < h; y++ {
		row := y * w
		for x := 0; x < w; x++ {
			x0 := max(0, x-radius)
			x1 := min(w-1, x+radius)
			sum := 0
			for xx := x0; xx <= x1; xx++ {
				sum += int(out[row+xx])
			}
			tmp[row+x] = uint8(sum / (x1 - x0 + 1))
		}
	}
	// Vertical separable box blur
	res := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		y0 := max(0, y-radius)
		y1 := min(h-1, y+radius)
		cnt := y1 - y0 + 1
		row := y * w
		for x := 0; x < w; x++ {
			sum := 0
			for yy := y0; yy <= y1; yy++ {
				sum += int(tmp[yy*w+x])
			}
			// Keep core masked pixels solid while feathering only near edges.
			if out[row+x] == 255 {
				v := sum / cnt
				if v > 200 {
					v = 255
				}
				res[row+x] = uint8(v)
			} else {
				res[row+x] = uint8(sum / cnt)
			}
		}
	}
	return res
}
