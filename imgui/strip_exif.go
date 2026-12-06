package imgui

import (
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) handleStripExifEventLocked(event pluginapi.UIEvent) eventOutcome {
	switch event.Node {
	case "btn.strip_adv_toggle":
		u.stripShowAdvanced = !u.stripShowAdvanced
		return handledOutcome(true, -1)

	case "chk.lossless":
		u.losslessStrip = !u.losslessStrip
		return handledOutcome(true, -1)

	case "chk.preserve_icc":
		u.preserveICC = !u.preserveICC
		u.preserveDirty = true
		return handledOutcome(true, -1)

	case "chk.auto_orient":
		u.autoOrient = !u.autoOrient
		u.autoOrientDirty = true
		u.previewLRU.Clear()
		var rm []string
		rm = append(rm, u.beforeAssets.DrainAll()...)
		rm = append(rm, u.thumbAssets.DrainAll()...)
		u.syncSelectedPreviewFromCacheLocked()
		return eventOutcome{
			handled:        true,
			shouldRender:   true,
			previewDelay:   15 * time.Millisecond,
			scheduleThumbs: true,
			removeAssets:   rm,
		}

	case "chk.overwrite":
		u.overwrite = !u.overwrite
		return handledOutcome(true, -1)
	}
	return eventOutcome{}
}
