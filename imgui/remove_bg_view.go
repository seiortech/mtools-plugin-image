package imgui

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildRemoveBGControlsLocked() []pluginapi.UINode {
	nodes := []pluginapi.UINode{
		liveNode("bg.mode", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label: u.t("bg.engine"),
			Value: string(u.bgMode),
			Style: "dropdown",
			Options: []pluginapi.SurfaceOption{
				{Value: string(imgproc.BGRemoveCornerFlood), Label: u.t("bg.engine_flood")},
				{Value: string(imgproc.BGRemovePaperLuminance), Label: u.t("bg.engine_paper")},
				{Value: string(imgproc.BGRemoveColorKey), Label: u.t("bg.engine_key")},
				{Value: string(imgproc.BGRemoveAISubject), Label: u.t("bg.engine_ai")},
			},
		}),
	}

	if u.bgMode == imgproc.BGRemoveAISubject {
		if !u.aiModelReady {
			descKey := "bg.ai_missing_desc"
			switch {
			case u.aiModelFound && !u.aiRuntimeFound:
				descKey = "bg.ai_missing_runtime_desc"
			case !u.aiModelFound && u.aiRuntimeFound:
				descKey = "bg.ai_missing_model_desc"
			}
			actionNodes := []pluginapi.UINode{
				liveNode("btn.ai_download", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("bg.ai_download"),
					Variant:  "primary",
					Disabled: u.downloadingAI,
				}),
				liveNode("btn.ai_locate", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("bg.ai_locate"),
					Variant: "secondary",
					PickFile: &pluginapi.UIFilePickerProps{
						Label:      u.t("bg.ai_locate"),
						Mode:       "open",
						Extensions: []string{"onnx"},
					},
				}),
			}
			if !u.aiRuntimeFound {
				actionNodes = append(actionNodes, liveNode("btn.ai_locate_runtime", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("bg.ai_locate_runtime"),
					Variant: "secondary",
					PickFile: &pluginapi.UIFilePickerProps{
						Label:      u.t("bg.ai_locate_runtime"),
						Mode:       "open",
						Extensions: []string{"dylib", "so", "dll"},
					},
				}))
			}
			nodes = append(nodes,
				statusBox("bg.ai_banner", "accent", u.t("bg.ai_missing_title")+": "+u.t(descKey)),
				liveNode("bg.ai_actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8, Wrap: true}, actionNodes...),
			)
		} else {
			nodes = append(nodes, statusBox("bg.ai_ok", "success", u.t("bg.ai_ready")))
		}
	} else {
		nodes = append(nodes,
			liveNode("slider.tolerance", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label: u.t("bg.tolerance", u.bgTolerance),
				Value: float64(u.bgTolerance),
				Min:   1,
				Max:   100,
				Step:  1,
			}),
		)
	}

	if u.bgMode == imgproc.BGRemoveColorKey {
		nodes = append(nodes,
			liveNode("lbl.bg_key_hex", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("bg.key_hex"),
				FontSize:   12,
				FontWeight: 500,
			}),
			liveNode("bg.key_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Align: "center", Wrap: true},
				liveNode("bg.key_hex", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       u.bgKeyHex,
					Placeholder: "#FFFFFF",
					Grow:        true,
					Disabled:    u.running,
				}),
				liveNode("btn.bg_eyedropper", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("edit.eyedropper"),
					Icon:     "droplet",
					Variant:  "secondary",
					Selected: u.bgKeyEyedropper,
					Disabled: u.running,
				}),
			),
			liveNode("bg.key_swatches", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 4, Wrap: true},
				liveNode("bg.key_swatch.ffffff", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "White", Variant: "ghost", Selected: strings.EqualFold(u.bgKeyHex, "#FFFFFF"), Height: 28}),
				liveNode("bg.key_swatch.000000", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Black", Variant: "ghost", Selected: strings.EqualFold(u.bgKeyHex, "#000000"), Height: 28}),
				liveNode("bg.key_swatch.00ff00", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Green", Variant: "ghost", Selected: strings.EqualFold(u.bgKeyHex, "#00FF00"), Height: 28}),
				liveNode("bg.key_swatch.0000ff", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Blue", Variant: "ghost", Selected: strings.EqualFold(u.bgKeyHex, "#0000FF"), Height: 28}),
			),
		)
	}
	if u.bgColorErr != "" {
		nodes = append(nodes, statusBox("bg.color_err", "danger", u.t("status.error", u.bgColorErr)))
	}

	nodes = append(nodes,
		liveNode("bg.fill", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("bg.fill"),
			Value:    u.bgFill,
			Style:    "dropdown",
			Disabled: u.running,
			Options: []pluginapi.SurfaceOption{
				{Value: "transparent", Label: u.t("bg.fill_transparent")},
				{Value: "white", Label: u.t("bg.fill_white")},
				{Value: "sage", Label: u.t("bg.fill_sage")},
				{Value: "solid", Label: u.t("bg.fill_solid")},
				{Value: "gradient", Label: u.t("bg.fill_gradient")},
				{Value: "image", Label: u.t("bg.fill_image")},
			},
		}),
	)

	switch u.bgFill {
	case "solid", "gradient":
		nodes = append(nodes,
			liveNode("lbl.bg_color_hex", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:       u.t("bg.color_hex"),
				FontSize:   12,
				FontWeight: 500,
			}),
			liveNode("bg.color_hex", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Value:       u.bgColorHex,
				Placeholder: "#E4EBE2",
				Disabled:    u.running,
			}),
			liveNode("bg.fill_swatches", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 4, Wrap: true},
				liveNode("bg.swatch.ffffff", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "White", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#FFFFFF"), Height: 28}),
				liveNode("bg.swatch.e4ebe2", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Sage", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#E4EBE2"), Height: 28}),
				liveNode("bg.swatch.1f2822", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Ink", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#1F2822"), Height: 28}),
				liveNode("bg.swatch.0ea5e9", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Blue", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#0EA5E9"), Height: 28}),
				liveNode("bg.swatch.d93829", pluginapi.UINodeButton, pluginapi.UIButtonProps{Label: "Red", Variant: "ghost", Selected: strings.EqualFold(u.bgColorHex, "#D93829"), Height: 28}),
			),
		)
		if u.bgFill == "gradient" {
			nodes = append(nodes,
				liveNode("lbl.bg_grad_hex2", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("bg.grad_hex2"),
					FontSize:   12,
					FontWeight: 500,
				}),
				liveNode("bg.grad_hex2", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       u.bgGradHex2,
					Placeholder: "#6B8064",
					Disabled:    u.running,
				}),
				liveNode("lbl.bg_grad_angle", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("bg.grad_angle"),
					FontSize:   12,
					FontWeight: 500,
				}),
				liveNode("bg.grad_angle", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
					Value:       strconv.Itoa(u.bgGradAngle),
					Placeholder: "135",
					Disabled:    u.running,
				}),
			)
		}
	case "image":
		label := u.t("bg.pick_image")
		if u.bgImagePath != "" {
			label = safeUIText(filepath.Base(u.bgImagePath), 120)
		}
		nodes = append(nodes,
			liveNode("bg.image_pick", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    label,
				Icon:     "plus",
				Disabled: u.running,
				PickFile: &pluginapi.UIFilePickerProps{
					Label:      u.t("bg.pick_image"),
					Mode:       "open",
					Extensions: imageExtensions,
				},
			}),
			liveNode("slider.bg_blur", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("bg.image_blur", u.bgImageBlur),
				Value:       float64(u.bgImageBlur),
				Min:         0,
				Max:         40,
				Step:        1,
				ValueSuffix: " px",
				Disabled:    u.running,
			}),
		)
	}

	bgAdvIcon := "chevron-down"
	bgAdvLabel := u.t("action.advanced_show")
	if u.bgShowAdvanced {
		bgAdvIcon = "chevron-up"
		bgAdvLabel = u.t("action.advanced_hide")
	}

	nodes = append(nodes,
		liveNode("btn.bg_adv_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    bgAdvLabel,
			Icon:     bgAdvIcon,
			Variant:  "ghost",
			Selected: u.bgShowAdvanced,
		}),
	)

	if u.bgShowAdvanced {
		nodes = append(nodes,
			liveNode("slider.feather", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("bg.feather", u.bgFeather),
				Value:       float64(u.bgFeather),
				Min:         0,
				Max:         30,
				Step:        1,
				ValueSuffix: " px",
				Disabled:    u.running,
			}),
			liveNode("bg.decontaminate", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
				Label:    u.t("bg.decontaminate"),
				Checked:  u.bgDecontaminate,
				Disabled: u.running,
			}),
			liveNode("bg.edge_shift", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("bg.edge_shift", u.bgEdgeShift),
				Value:       float64(u.bgEdgeShift),
				Min:         -4,
				Max:         4,
				Step:        1,
				ValueSuffix: " px",
				Disabled:    u.running,
			}),
			liveNode("btn.ai_models_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("bg.ai_models_title"),
				Variant:  "ghost",
				Selected: u.showModelManager,
			}),
		)
		if u.showModelManager {
			installed := imgproc.ListInstalledAIModels(u.sharedToolsDir, u.dataDir, u.customModelPath, u.customInpaintModelPath, u.customRTPath)
			if len(installed) == 0 {
				nodes = append(nodes, liveNode("ai.models_empty", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:     u.t("bg.ai_models_empty"),
					Variant:  "muted",
					FontSize: 12,
				}))
			} else {
				for idx, m := range installed {
					nodes = append(nodes, liveNode(fmt.Sprintf("ai.model_row.%d", idx), pluginapi.UINodeRow, pluginapi.UIContainerProps{
						Gap:         6,
						Align:       "center",
						PaddingV:    4,
						PaddingH:    6,
						Surface:     "paper",
						BorderSides: [4]int{0, 0, 1, 0},
						BorderToken: "quiet",
					},
						liveNode(fmt.Sprintf("ai.model_lbl.%d", idx), pluginapi.UINodeText, pluginapi.UITextProps{
							Text:        safeUIText(fmt.Sprintf("%s • %s", m.Name, humanBytes(m.SizeBytes)), 120),
							FontSize:    12,
							Grow:        true,
							SingleLine:  true,
							TabularNums: true,
						}),
						liveNode(fmt.Sprintf("ai.model_del.%d", idx), pluginapi.UINodeButton, pluginapi.UIButtonProps{
							Label:    u.t("action.remove"),
							Icon:     "close",
							IconOnly: true,
							Variant:  "ghost",
							Width:    32,
							Height:   32,
							Disabled: u.running,
							Tooltip:  u.t("action.remove"),
						}),
					))
				}
			}
		}
	}
	return nodes
}
