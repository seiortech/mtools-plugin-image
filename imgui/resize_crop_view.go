package imgui

import (
	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildResizeCropControlsLocked() []pluginapi.UINode {
	var dimInputs []pluginapi.UINode
	switch u.resizeMode {
	case imgproc.ResizeFit, imgproc.ResizeExact:
		dimInputs = append(dimInputs,
			liveNode("resize.dims", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8},
				liveNode("resize.w_col", pluginapi.UINodeColumn, pluginapi.UIContainerProps{Gap: 4, Grow: true},
					liveNode("lbl.resize_w", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("resize.width"), FontSize: 12, FontWeight: 500}),
					liveNode("input.width", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{Placeholder: u.t("resize.width"), Value: u.resizeW, Disabled: u.running}),
				),
				liveNode("resize.h_col", pluginapi.UINodeColumn, pluginapi.UIContainerProps{Gap: 4, Grow: true},
					liveNode("lbl.resize_h", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("resize.height"), FontSize: 12, FontWeight: 500}),
					liveNode("input.height", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{Placeholder: u.t("resize.height"), Value: u.resizeH, Disabled: u.running}),
				),
			),
		)
	case imgproc.ResizePercent:
		dimInputs = append(dimInputs,
			liveNode("lbl.resize_pct", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("resize.percent"), FontSize: 12, FontWeight: 500}),
			liveNode("input.percent", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{Placeholder: u.t("resize.percent"), Value: u.resizePct, Disabled: u.running}),
		)
	}

	nodes := []pluginapi.UINode{
		liveNode("resize.mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("resize.mode"),
			Value:    string(u.resizeMode),
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: string(imgproc.ResizeNone), Label: "None"},
				{Value: string(imgproc.ResizeFit), Label: "Fit"},
				{Value: string(imgproc.ResizeExact), Label: "Exact"},
				{Value: string(imgproc.ResizePercent), Label: "Scale %"},
			},
		}),
	}
	nodes = append(nodes, dimInputs...)
	nodes = append(nodes,
		dividerNode("div.crop"),
		liveNode("crop.aspect", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("crop.aspect"),
			Value:    u.cropAspect,
			Style:    "dropdown",
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: "free", Label: "Free"},
				{Value: "1:1", Label: "1:1"},
				{Value: "4:3", Label: "4:3"},
				{Value: "16:9", Label: "16:9"},
				{Value: "3:2", Label: "3:2"},
			},
		}),
		liveNode("crop.transforms", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Wrap: true},
			liveNode("btn.rotate_cw", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("crop.rotate_cw"), Variant: "secondary", Icon: "rotate", Disabled: u.running}),
			liveNode("btn.flip_h", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("crop.flip_h"), Variant: "secondary", Disabled: u.running}),
			liveNode("btn.crop_reset", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("crop.reset"), Variant: "ghost", Disabled: u.running}),
			liveNode("btn.apply_aspect_all", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("crop.apply_all"), Variant: "ghost", Disabled: u.running || len(u.items) <= 1}),
		),
	)
	return nodes
}

func cropAspectRatio(aspect string) (bool, float64) {
	switch aspect {
	case "1:1":
		return true, 1.0
	case "4:3":
		return true, 4.0 / 3.0
	case "16:9":
		return true, 16.0 / 9.0
	case "3:2":
		return true, 3.0 / 2.0
	default:
		return false, 0
	}
}

func buildCropStaticOps(cx, cy, cw, ch float64) []pluginapi.UICanvasOp {
	ops := []pluginapi.UICanvasOp{
		{Kind: "rect", X: cx, Y: cy, W: cw, H: 2, Token: "accent"},
		{Kind: "rect", X: cx, Y: cy + ch - 2, W: cw, H: 2, Token: "accent"},
		{Kind: "rect", X: cx, Y: cy, W: 2, H: ch, Token: "accent"},
		{Kind: "rect", X: cx + cw - 2, Y: cy, W: 2, H: ch, Token: "accent"},
	}
	return append(ops, buildCropDimOps(cx, cy, cw, ch)...)
}

func buildCropDimOps(cx, cy, cw, ch float64) []pluginapi.UICanvasOp {
	return []pluginapi.UICanvasOp{
		// Rule-of-thirds vertical lines (rendered as 1px rect because host "line" op is horizontal)
		{Kind: "rect", X: cx + cw/3, Y: cy, W: 1, H: ch, Token: "paper"},
		{Kind: "rect", X: cx + 2*cw/3, Y: cy, W: 1, H: ch, Token: "paper"},
		// Rule-of-thirds horizontal lines
		{Kind: "rect", X: cx, Y: cy + ch/3, W: cw, H: 1, Token: "paper"},
		{Kind: "rect", X: cx, Y: cy + 2*ch/3, W: cw, H: 1, Token: "paper"},
	}
}
