package imgui

import (
	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildCompressControlsLocked() []pluginapi.UINode {
	nodes := []pluginapi.UINode{
		liveNode("compress.presets", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 4, Wrap: true},
			liveNode("preset.web", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_web"), Variant: "ghost", Height: 28, Disabled: u.running}),
			liveNode("preset.social", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_social"), Variant: "ghost", Height: 28, Disabled: u.running}),
			liveNode("preset.email", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_email"), Variant: "ghost", Height: 28, Disabled: u.running}),
			liveNode("preset.privacy", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_privacy"), Variant: "ghost", Height: 28, Disabled: u.running}),
			liveNode("preset.archive", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: u.t("compress.preset_archive"), Variant: "ghost", Height: 28, Disabled: u.running}),
		),
		liveNode("compress.mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("compress.mode_label"),
			Value:    u.compressMode,
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: "convert", Label: u.t("compress.mode_convert")},
				{Value: "compress_only", Label: u.t("compress.mode_keep")},
			},
		}),
	}

	if u.compressMode != "compress_only" {
		nodes = append(nodes, liveNode("compress.format", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("compress.format"),
			Value:    string(u.targetFormat),
			Style:    "dropdown",
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: string(imgproc.FormatWebP), Label: "WebP"},
				{Value: string(imgproc.FormatAVIF), Label: "AVIF"},
				{Value: string(imgproc.FormatPNG), Label: "PNG"},
				{Value: string(imgproc.FormatJPG), Label: "JPG"},
				{Value: string(imgproc.FormatGIF), Label: "GIF"},
				{Value: string(imgproc.FormatBMP), Label: "BMP"},
				{Value: string(imgproc.FormatTIFF), Label: "TIFF"},
				{Value: string(imgproc.FormatICO), Label: "ICO"},
				{Value: string(imgproc.FormatSVG), Label: "SVG (Minify)"},
			},
		}))
	}

	advIcon := "chevron-down"
	advLabel := u.t("action.advanced_show")
	if u.compressShowAdvanced {
		advIcon = "chevron-up"
		advLabel = u.t("action.advanced_hide")
	}

	nodes = append(nodes,
		liveNode("slider.quality", pluginapi.UINodeSlider, pluginapi.UISliderProps{
			Label:       u.t("compress.quality", u.quality),
			Value:       float64(u.quality),
			Min:         10,
			Max:         100,
			Step:        1,
			ValueSuffix: "%",
			Disabled:    u.running,
		}),
		liveNode("btn.compress_adv_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    advLabel,
			Icon:     advIcon,
			Variant:  "ghost",
			Selected: u.compressShowAdvanced,
		}),
	)

	if u.compressShowAdvanced {
		nodes = append(nodes,
			liveNode("compress.maxsize", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label:    u.t("compress.max_size"),
				Value:    u.maxSizePreset,
				Style:    "dropdown",
				Disabled: u.running,
				Options: []pluginapi.SurfaceOption{
					{Value: "none", Label: "Off"},
					{Value: "500kb", Label: "500 KB"},
					{Value: "1mb", Label: "1 MB"},
					{Value: "2mb", Label: "2 MB"},
					{Value: "5mb", Label: "5 MB"},
				},
			}),
			liveNode("chk.auto_downscale", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("compress.auto_downscale"), Checked: u.autoDownscale, Disabled: u.running}),
			liveNode("chk.skip_larger", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("compress.skip_larger"), Checked: u.skipIfLarger, Disabled: u.running}),
			liveNode("chk.apply_edits", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("compress.apply_edits"), Checked: u.applyEditsToExport, Disabled: u.running}),
		)
	}
	return nodes
}
