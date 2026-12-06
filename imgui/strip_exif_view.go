package imgui

import (
	"fmt"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildStripControlsLocked() []pluginapi.UINode {
	var banner pluginapi.UINode
	var details string
	if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
		m := u.items[u.selectedIdx].Meta
		if m.HasPrivacyRisk() {
			banner = statusBox("exif.risk", "accent", u.t("exif.status_risk"))
			details = fmt.Sprintf("EXIF: %v • GPS: %v • XMP: %v • Tags: %d", m.HasEXIF, m.HasGPS, m.HasXMP, m.TagCount)
			if m.GPSLabel != "" {
				details += " • " + m.GPSLabel
			}
		} else {
			banner = statusBox("exif.clean", "success", u.t("exif.status_clean"))
			details = "EXIF/GPS/XMP: None"
		}
	}

	nodes := []pluginapi.UINode{
		liveNode("lbl.exif", pluginapi.UINodeText, pluginapi.UITextProps{Text: u.t("exif.summary"), FontSize: 13, FontWeight: 700}),
	}
	if banner.ID != "" {
		nodes = append(nodes, banner)
	}
	if details != "" {
		nodes = append(nodes, liveNode("exif.details", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     details,
			Variant:  "muted",
			FontSize: 12,
		}))
	}
	advIcon := "chevron-down"
	advLabel := u.t("action.advanced_show")
	if u.stripShowAdvanced {
		advIcon = "chevron-up"
		advLabel = u.t("action.advanced_hide")
	}

	nodes = append(nodes,
		liveNode("chk.lossless", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("exif.lossless"), Checked: u.losslessStrip, Disabled: u.running}),
		liveNode("chk.overwrite", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("exif.overwrite"), Checked: u.overwrite, Disabled: u.running}),
		liveNode("btn.strip_adv_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    advLabel,
			Icon:     advIcon,
			Variant:  "ghost",
			Selected: u.stripShowAdvanced,
		}),
	)
	if u.stripShowAdvanced {
		nodes = append(nodes,
			liveNode("chk.preserve_icc", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("exif.preserve_icc"), Checked: u.preserveICC, Disabled: u.running}),
			liveNode("chk.auto_orient", pluginapi.UINodeToggle, pluginapi.UIToggleProps{Label: u.t("exif.auto_orient"), Checked: u.autoOrient, Disabled: u.running}),
		)
	}
	return nodes
}
