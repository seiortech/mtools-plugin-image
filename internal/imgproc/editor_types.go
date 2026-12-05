package imgproc

import (
	"fmt"
	"image/color"
	"math"
	"strconv"
	"strings"
)

const MaxEditOps = 256

// PointNorm represents a normalized [0..1] point in image space.
type PointNorm struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// RectNorm represents a normalized [0..1] rectangle in image space.
type RectNorm struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Clamp constrains r within [0..1] bounds with positive size.
func (r RectNorm) Clamp() RectNorm {
	if math.IsNaN(r.X) || math.IsInf(r.X, 0) ||
		math.IsNaN(r.Y) || math.IsInf(r.Y, 0) ||
		math.IsNaN(r.W) || math.IsInf(r.W, 0) ||
		math.IsNaN(r.H) || math.IsInf(r.H, 0) {
		return RectNorm{X: 0, Y: 0, W: 0.1, H: 0.1}
	}
	if r.X < 0 {
		r.W += r.X
		r.X = 0
	}
	if r.Y < 0 {
		r.H += r.Y
		r.Y = 0
	}
	if r.X >= 1 {
		r.X = 0.99
	}
	if r.Y >= 1 {
		r.Y = 0.99
	}
	if r.W < 0 {
		r.W = 0
	}
	if r.H < 0 {
		r.H = 0
	}
	if r.X+r.W > 1 {
		r.W = 1 - r.X
	}
	if r.Y+r.H > 1 {
		r.H = 1 - r.Y
	}
	return r
}

// ParseHexColor parses "#RRGGBB", "RRGGBB", or "#RRGGBBAA" into RGBA.
func ParseHexColor(s string) (color.RGBA, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 && len(s) != 8 {
		return color.RGBA{}, fmt.Errorf("%w: %q", ErrInvalidHexColor, s)
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.RGBA{}, fmt.Errorf("%w: %q", ErrInvalidHexColor, s)
	}
	if len(s) == 6 {
		return color.RGBA{
			R: uint8(v >> 16),
			G: uint8(v >> 8),
			B: uint8(v),
			A: 255,
		}, nil
	}
	return color.RGBA{
		R: uint8(v >> 24),
		G: uint8(v >> 16),
		B: uint8(v >> 8),
		A: uint8(v),
	}, nil
}

// FormatHexColor formats an RGB color as #RRGGBB.
func FormatHexColor(c color.RGBA) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
}

type InpaintEngine string

const (
	InpaintEngineTelea      InpaintEngine = "telea"
	InpaintEnginePatchMatch InpaintEngine = "patchmatch"
	InpaintEngineAI         InpaintEngine = "ai"
)

type InpaintModelPreset string

const (
	InpaintPresetLaMa  InpaintModelPreset = "lama"
	InpaintPresetMIGAN InpaintModelPreset = "migan"
)

type InpaintAISpec struct {
	ModelPath      string
	RuntimePath    string
	DataDir        string
	SharedToolsDir string
}

type MaskStroke struct {
	Points       []PointNorm `json:"points"`
	DiameterFrac float64     `json:"diameter_frac"`
	Eraser       bool        `json:"eraser,omitempty"`
}

type BrushMode string

const (
	BrushPaint        BrushMode = "paint"
	BrushHighlighter  BrushMode = "highlighter"
	BrushEraseAlpha   BrushMode = "erase_alpha"
	BrushEraseRestore BrushMode = "erase_restore"
)

type RedactMode string

const (
	RedactPixelate RedactMode = "pixelate"
	RedactBlur     RedactMode = "blur"
)

type ShapeKind string

const (
	ShapeArrow   ShapeKind = "arrow"
	ShapeRect    ShapeKind = "rect"
	ShapeEllipse ShapeKind = "ellipse"
	ShapeLine    ShapeKind = "line"
)

type FontStyle string

const (
	FontSans   FontStyle = "sans"
	FontBold   FontStyle = "bold"
	FontItalic FontStyle = "italic"
	FontMono   FontStyle = "mono"
)

type EditOpKind string

const (
	EditOpInpaint   EditOpKind = "inpaint"
	EditOpFillBG    EditOpKind = "fill_bg"
	EditOpFloodFill EditOpKind = "flood_fill"
	EditOpBrush     EditOpKind = "brush"
	EditOpClone     EditOpKind = "clone"
	EditOpRedact    EditOpKind = "redact"
	EditOpShape     EditOpKind = "shape"
	EditOpText      EditOpKind = "text"
	EditOpCallout   EditOpKind = "callout"
	EditOpAIPrompt  EditOpKind = "ai_prompt"
)

type InpaintOp struct {
	Engine        InpaintEngine `json:"engine"`
	Strokes       []MaskStroke  `json:"strokes"`
	AutoFillLoops bool          `json:"auto_fill_loops"`
	DilatePx      int           `json:"dilate_px"`
}

type FillBGOp struct {
	Spec        BGRemoveSpec `json:"spec"`
	RemoveFirst bool         `json:"remove_first,omitempty"`
}

type FloodFillOp struct {
	Origin    PointNorm `json:"origin"`
	ColorHex  string    `json:"color_hex"`
	Tolerance int       `json:"tolerance"`
	Erase     bool      `json:"erase,omitempty"`
}

type BrushOp struct {
	Mode         BrushMode   `json:"mode"`
	Points       []PointNorm `json:"points"`
	DiameterFrac float64     `json:"diameter_frac"`
	ColorHex     string      `json:"color_hex"`
	Opacity      float64     `json:"opacity"` // 0..1
}

type CloneOp struct {
	Src          PointNorm   `json:"src"`
	Points       []PointNorm `json:"points"`
	DiameterFrac float64     `json:"diameter_frac"`
	Opacity      float64     `json:"opacity"` // 0..1
}

type RedactOp struct {
	Mode         RedactMode   `json:"mode"`
	Rect         *RectNorm    `json:"rect,omitempty"`
	Strokes      []MaskStroke `json:"strokes,omitempty"`
	Strength     int          `json:"strength"` // block px or blur sigma
}

type ShapeOp struct {
	Kind       ShapeKind `json:"kind"`
	Start      PointNorm `json:"start"`
	End        PointNorm `json:"end"`
	ColorHex   string    `json:"color_hex"`
	StrokeFrac float64   `json:"stroke_frac"`
	Filled     bool      `json:"filled,omitempty"`
	Opacity    float64   `json:"opacity"` // 0..1
}

type TextOp struct {
	Text            string    `json:"text"`
	Rect            RectNorm  `json:"rect"`
	ColorHex        string    `json:"color_hex"`
	BgColorHex      string    `json:"bg_color_hex,omitempty"`
	OutlineColorHex string    `json:"outline_color_hex,omitempty"`
	FontStyle       FontStyle `json:"font_style"`
	FontSizeFrac    float64   `json:"font_size_frac"`
	Opacity         float64   `json:"opacity"` // 0..1
}

type CalloutOp struct {
	Number     int     `json:"number"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	RadiusFrac float64 `json:"radius_frac"`
	ColorHex   string  `json:"color_hex"`
}

type AIPromptOp struct {
	Prompt         string       `json:"prompt"`
	NegativePrompt string       `json:"negative_prompt,omitempty"`
	ProfileID      string       `json:"profile_id"`
	Provider       string       `json:"provider"`
	Model          string       `json:"model"`
	Strength       float64      `json:"strength,omitempty"`
	Strokes        []MaskStroke `json:"strokes,omitempty"`
	AutoFillLoops  bool         `json:"auto_fill_loops,omitempty"`
	FeatherPx      int          `json:"feather_px,omitempty"`
	ResultPath     string       `json:"result_path"`
}

type EditOp struct {
	ID        string       `json:"id"`
	Kind      EditOpKind   `json:"kind"`
	Label     string       `json:"label"`
	Hidden    bool         `json:"hidden,omitempty"`
	Inpaint   *InpaintOp   `json:"inpaint,omitempty"`
	FillBG    *FillBGOp    `json:"fill_bg,omitempty"`
	FloodFill *FloodFillOp `json:"flood_fill,omitempty"`
	Brush     *BrushOp     `json:"brush,omitempty"`
	Clone     *CloneOp     `json:"clone,omitempty"`
	Redact    *RedactOp    `json:"redact,omitempty"`
	Shape     *ShapeOp     `json:"shape,omitempty"`
	Text      *TextOp      `json:"text,omitempty"`
	Callout   *CalloutOp   `json:"callout,omitempty"`
	AIPrompt  *AIPromptOp  `json:"aiprompt,omitempty"`
}

type AdjustmentsSpec struct {
	Brightness float64 `json:"brightness"` // -100..100
	Contrast   float64 `json:"contrast"`   // -100..100
	Saturation float64 `json:"saturation"` // -100..100
	Exposure   float64 `json:"exposure"`   // -100..100
	Sharpen    float64 `json:"sharpen"`    // 0..100
	Preset     string  `json:"preset"`     // "", "auto", "grayscale", "sepia", "invert", "doc_scan"
}

func (a AdjustmentsSpec) IsIdentity() bool {
	return a.Brightness == 0 &&
		a.Contrast == 0 &&
		a.Saturation == 0 &&
		a.Exposure == 0 &&
		a.Sharpen == 0 &&
		(a.Preset == "" || a.Preset == "none")
}

type WatermarkSpec struct {
	Enabled   bool    `json:"enabled"`
	Kind      string  `json:"kind"`      // "text", "logo"
	Text      string  `json:"text"`
	LogoPath  string  `json:"logo_path"`
	Placement string  `json:"placement"` // "br", "bl", "tr", "tl", "center", "tiled"
	Scale     float64 `json:"scale"`     // 0.05..0.5
	Opacity   float64 `json:"opacity"`   // 0.05..1.0
	ColorHex  string  `json:"color_hex"`
	AngleDeg  float64 `json:"angle_deg"`
}

// EditStack stores non-destructive ordered edit operations with undo/redo cursor,
// global adjustments, and watermark settings.
type EditStack struct {
	Ops       []EditOp        `json:"ops,omitempty"`
	Cursor    int             `json:"cursor"`
	Adjust    AdjustmentsSpec `json:"adjust"`
	Watermark WatermarkSpec   `json:"watermark"`
}

func (s *EditStack) Push(op EditOp) {
	if s.Cursor < len(s.Ops) {
		s.Ops = append([]EditOp(nil), s.Ops[:s.Cursor]...)
	}
	s.Ops = append(s.Ops, op)
	if len(s.Ops) > MaxEditOps {
		trim := len(s.Ops) - MaxEditOps
		s.Ops = append([]EditOp(nil), s.Ops[trim:]...)
	}
	s.Cursor = len(s.Ops)
}

func (s *EditStack) CanUndo() bool { return s.Cursor > 0 }
func (s *EditStack) CanRedo() bool { return s.Cursor < len(s.Ops) }

func (s *EditStack) Undo() bool {
	if !s.CanUndo() {
		return false
	}
	s.Cursor--
	return true
}

func (s *EditStack) Redo() bool {
	if !s.CanRedo() {
		return false
	}
	s.Cursor++
	return true
}

func (s *EditStack) ActiveOps() []EditOp {
	if s.Cursor <= 0 || len(s.Ops) == 0 {
		return nil
	}
	n := min(s.Cursor, len(s.Ops))
	return s.Ops[:n]
}

func (s *EditStack) RemoveByID(id string) bool {
	if id == "" || s.Cursor <= 0 {
		return false
	}
	active := s.ActiveOps()
	for i, op := range active {
		if op.ID == id {
			next := make([]EditOp, 0, len(active)-1)
			next = append(next, active[:i]...)
			next = append(next, active[i+1:]...)
			s.Ops = next
			s.Cursor = len(next)
			return true
		}
	}
	return false
}

func (s *EditStack) UpdateText(id string, fn func(*TextOp)) bool {
	if id == "" || fn == nil {
		return false
	}
	for i := 0; i < min(s.Cursor, len(s.Ops)); i++ {
		if s.Ops[i].ID == id && s.Ops[i].Kind == EditOpText && s.Ops[i].Text != nil {
			cp := *s.Ops[i].Text
			fn(&cp)
			s.Ops[i].Text = &cp
			if txt := strings.TrimSpace(cp.Text); txt != "" {
				if len(txt) > 20 {
					txt = txt[:17] + "..."
				}
				s.Ops[i].Label = "Text: " + txt
			}
			return true
		}
	}
	return false
}

func (s *EditStack) ToggleVisibility(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < min(s.Cursor, len(s.Ops)); i++ {
		if s.Ops[i].ID == id {
			s.Ops[i].Hidden = !s.Ops[i].Hidden
			return true
		}
	}
	return false
}

func (s EditStack) HasEdits() bool {
	return s.Cursor > 0 || !s.Adjust.IsIdentity() || s.Watermark.Enabled
}

func (s EditStack) HasTransparencyOps() bool {
	for _, op := range s.ActiveOps() {
		switch op.Kind {
		case EditOpBrush:
			if op.Brush != nil && op.Brush.Mode == BrushEraseAlpha {
				return true
			}
		case EditOpFloodFill:
			if op.FloodFill != nil && op.FloodFill.Erase {
				return true
			}
		case EditOpFillBG:
			if op.FillBG != nil && (op.FillBG.Spec.BgFill == "" || op.FillBG.Spec.BgFill == "transparent") {
				return true
			}
		}
	}
	return false
}

func (s EditStack) Clone() EditStack {
	out := s
	if len(s.Ops) > 0 {
		out.Ops = make([]EditOp, len(s.Ops))
		for i, op := range s.Ops {
			out.Ops[i] = cloneEditOp(op)
		}
	}
	return out
}

func cloneEditOp(op EditOp) EditOp {
	if op.Inpaint != nil {
		cp := *op.Inpaint
		cp.Strokes = make([]MaskStroke, len(op.Inpaint.Strokes))
		for i, st := range op.Inpaint.Strokes {
			stCp := st
			stCp.Points = append([]PointNorm(nil), st.Points...)
			cp.Strokes[i] = stCp
		}
		op.Inpaint = &cp
	}
	if op.FillBG != nil {
		cp := *op.FillBG
		op.FillBG = &cp
	}
	if op.FloodFill != nil {
		cp := *op.FloodFill
		op.FloodFill = &cp
	}
	if op.Brush != nil {
		cp := *op.Brush
		cp.Points = append([]PointNorm(nil), op.Brush.Points...)
		op.Brush = &cp
	}
	if op.Clone != nil {
		cp := *op.Clone
		cp.Points = append([]PointNorm(nil), op.Clone.Points...)
		op.Clone = &cp
	}
	if op.Redact != nil {
		cp := *op.Redact
		if op.Redact.Rect != nil {
			rc := *op.Redact.Rect
			cp.Rect = &rc
		}
		if len(op.Redact.Strokes) > 0 {
			cp.Strokes = make([]MaskStroke, len(op.Redact.Strokes))
			for i, st := range op.Redact.Strokes {
				stCp := st
				stCp.Points = append([]PointNorm(nil), st.Points...)
				cp.Strokes[i] = stCp
			}
		}
		op.Redact = &cp
	}
	if op.Shape != nil {
		cp := *op.Shape
		op.Shape = &cp
	}
	if op.Text != nil {
		cp := *op.Text
		op.Text = &cp
	}
	if op.Callout != nil {
		cp := *op.Callout
		op.Callout = &cp
	}
	if op.AIPrompt != nil {
		cp := *op.AIPrompt
		if len(op.AIPrompt.Strokes) > 0 {
			cp.Strokes = make([]MaskStroke, len(op.AIPrompt.Strokes))
			for i, st := range op.AIPrompt.Strokes {
				stCp := st
				stCp.Points = append([]PointNorm(nil), st.Points...)
				cp.Strokes[i] = stCp
			}
		}
		op.AIPrompt = &cp
	}
	return op
}
