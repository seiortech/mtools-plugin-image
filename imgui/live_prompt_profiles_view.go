package imgui

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) buildAIProfilesDialogLocked() pluginapi.UINode {
	store := u.ensureAIProfileStoreLocked()
	profiles := store.List()
	u.profileBtnTargets = make(map[string]string)

	tab := u.profilesModalTab
	if tab != "presets" && tab != "custom" && tab != "local" {
		tab = "presets"
	}

	children := []pluginapi.UINode{
		liveNode("profiles.tabs", pluginapi.UINodeTabs, pluginapi.UITabsProps{
			Active:  tab,
			Compact: true,
			Tabs: []pluginapi.SurfaceOption{
				{Value: "presets", Label: u.t("profiles.tab_presets")},
				{Value: "custom", Label: u.t("profiles.tab_custom")},
				{Value: "local", Label: u.t("profiles.tab_local")},
			},
		}),
	}

	if u.profileFormErr != "" {
		children = append(children, statusBox("profiles.err", "danger", safeUIText(u.profileFormErr, 256)))
	} else if u.profileFormSavedMsg != "" {
		children = append(children, statusBox("profiles.saved", "success", safeUIText(u.profileFormSavedMsg, 200)))
	}

	var bodyNodes []pluginapi.UINode
	switch tab {
	case "custom":
		bodyNodes = u.buildCustomAPITabLocked(profiles)
	case "local":
		bodyNodes = u.buildLocalTabLocked(profiles)
	default:
		bodyNodes = u.buildPresetsTabLocked(profiles)
	}

	children = append(children, liveNode("profiles.scroll", pluginapi.UINodeScroll, pluginapi.UIContainerProps{
		Gap:       12,
		Padding:   2,
		MaxHeight: 460,
	}, bodyNodes...))

	customCount := u.countCustomAPIProfilesLocked()
	showCustomForm := tab == "custom" && (customCount == 0 || u.profilesCustomFormOpen)

	footer := []pluginapi.UINode{
		liveNode("btn.profiles_close", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("profiles.close"),
			Variant: "secondary",
		}),
	}
	if showCustomForm || tab == "local" {
		if !u.profileDraft.BuiltIn && u.profileEditID != "" {
			footer = append(footer, liveNode("btn.profiles_delete", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("profiles.delete"),
				Variant: "danger",
			}))
		}
		footer = append(footer, liveNode("btn.profiles_save", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("profiles.save_and_use"),
			Variant: "primary",
		}))
	}
	children = append(children, liveNode("profiles.footer", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:     8,
		Justify: "end",
		Wrap:    true,
	}, footer...))

	return liveNode("prompt.profiles_dialog", pluginapi.UINodeDialog, pluginapi.UIDialogProps{
		Title:       u.t("profiles.modal_title"),
		Subtitle:    safeUIText(u.t("profiles.modal_subtitle"), 140),
		Open:        true,
		Blocking:    false,
		Width:       680,
		BorderWidth: 4,
		Shadow:      [2]int{8, 8},
		Padding:     16,
	}, children...)
}

func (u *LiveUI) buildPresetsTabLocked(profiles []imgproc.AIModelProfile) []pluginapi.UINode {
	modelIdx := 0
	nextUseID := func() string {
		id := fmt.Sprintf("btn.profiles_use.%d", modelIdx)
		modelIdx++
		return id
	}

	buildProviderCard := func(
		cardID string,
		title string,
		hostLabel string,
		provider imgproc.AIProviderKind,
		keyInputPrefix string,
		keyDraft string,
		showKey bool,
		placeholder string,
		showChkID string,
		saveBtnID string,
		clearBtnID string,
	) pluginapi.UINode {
		hasKey := strings.TrimSpace(u.ensureAIProfileStoreLocked().ProviderKey(provider)) != ""
		statusText := u.t("profiles.status_no_key")
		statusVariant := "warning"
		if hasKey {
			statusText = u.t("profiles.status_ready")
			statusVariant = "success"
		}

		var modelButtons []pluginapi.UINode
		for _, pr := range profiles {
			if !pr.BuiltIn || pr.Mode != "api" || pr.Provider != provider {
				continue
			}
			lbl := pr.Name
			if u.promptProfileID == pr.ID {
				lbl = fmt.Sprintf("%s (%s)", pr.Name, u.t("profiles.active_suffix"))
			}
			btnID := nextUseID()
			u.profileBtnTargets[btnID] = pr.ID
			modelButtons = append(modelButtons, liveNode(btnID, pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    safeUIText(lbl, 90),
				Selected: u.promptProfileID == pr.ID,
				Variant:  "secondary",
			}))
		}

		keyActs := []pluginapi.UINode{
			liveNode(saveBtnID, pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("profiles.save_key"),
				Variant: "primary",
			}),
		}
		if hasKey {
			keyActs = append(keyActs, liveNode(clearBtnID, pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("profiles.clear_key"),
				Variant: "ghost",
			}))
		}

		cardNodes := []pluginapi.UINode{
			liveNode(cardID+".hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:     8,
				Justify: "between",
				Align:   "center",
				Wrap:    true,
			},
				liveNode(cardID+".title", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       title,
					FontSize:   14,
					FontWeight: 700,
				}),
				liveNode(cardID+".meta", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8, Align: "center"},
					liveNode(cardID+".host", pluginapi.UINodeText, pluginapi.UITextProps{
						Text:     hostLabel,
						FontSize: 11,
						Variant:  "muted",
					}),
					liveNode(cardID+".status", pluginapi.UINodeText, pluginapi.UITextProps{
						Text:       statusText,
						FontSize:   12,
						FontWeight: 600,
						Variant:    statusVariant,
					}),
				),
			),
			liveNode(fmt.Sprintf("%s.%d", keyInputPrefix, u.profileDraftGen), pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Value:       keyDraft,
				Placeholder: placeholder,
				Password:    !showKey,
			}),
			liveNode(cardID+".key_bar", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:     8,
				Justify: "between",
				Align:   "center",
				Wrap:    true,
			},
				liveNode(showChkID, pluginapi.UINodeToggle, pluginapi.UIToggleProps{
					Label:   u.t("profiles.show_key"),
					Checked: showKey,
				}),
				liveNode(cardID+".key_acts", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6}, keyActs...),
			),
		}
		if len(modelButtons) > 0 {
			cardNodes = append(cardNodes, liveNode(cardID+".models", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:  6,
				Wrap: true,
			}, modelButtons...))
		}

		return liveNode(cardID, pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Gap:         8,
			Padding:     12,
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 1, 0},
			BorderToken: "quiet",
		}, cardNodes...)
	}

	return []pluginapi.UINode{
		buildProviderCard(
			"profiles.openai_card",
			u.t("profiles.openai_title"),
			"api.openai.com",
			imgproc.AIProviderOpenAI,
			"profiles.openai_key",
			u.profileOpenAIKeyDraft,
			u.profileShowOpenAIKey,
			u.t("prompt.quick_key_ph_openai"),
			"chk.profiles_show_openai_key",
			"btn.profiles_save_openai_key",
			"btn.profiles_clear_openai_key",
		),
		buildProviderCard(
			"profiles.gemini_card",
			u.t("profiles.gemini_title"),
			"generativelanguage.googleapis.com",
			imgproc.AIProviderGemini,
			"profiles.gemini_key",
			u.profileGeminiKeyDraft,
			u.profileShowGeminiKey,
			u.t("prompt.quick_key_ph_gemini"),
			"chk.profiles_show_gemini_key",
			"btn.profiles_save_gemini_key",
			"btn.profiles_clear_gemini_key",
		),
	}
}

func (u *LiveUI) buildCustomAPITabLocked(profiles []imgproc.AIModelProfile) []pluginapi.UINode {
	var customProfiles []imgproc.AIModelProfile
	for _, p := range profiles {
		if !p.BuiltIn && p.Mode == "api" {
			customProfiles = append(customProfiles, p)
		}
	}

	showForm := len(customProfiles) == 0 || u.profilesCustomFormOpen
	if !showForm {
		nodes := []pluginapi.UINode{
			liveNode("profiles.custom_hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:     8,
				Justify: "between",
				Align:   "center",
				Wrap:    true,
			},
				liveNode("profiles.custom_list_title", pluginapi.UINodeText, pluginapi.UITextProps{
					Text:       u.t("profiles.saved_custom"),
					FontSize:   13,
					FontWeight: 700,
				}),
				liveNode("btn.profiles_new_api", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("profiles.new_api"),
					Variant: "primary",
				}),
			),
		}
		var rows []pluginapi.UINode
		for i, cp := range customProfiles {
			host := cp.BaseURL
			if pu, err := url.Parse(cp.BaseURL); err == nil && pu.Host != "" {
				host = pu.Host
			}
			meta := fmt.Sprintf("%s · %s", string(cp.Provider), host)
			if cp.Model != "" {
				meta = fmt.Sprintf("%s · %s", meta, cp.Model)
			}
			rowBorder := "quiet"
			if u.profileEditID == cp.ID {
				rowBorder = "accent"
			}
			rows = append(rows, liveNode(fmt.Sprintf("profiles.custom_row.%d", i), pluginapi.UINodeRow, pluginapi.UIContainerProps{
				Gap:         8,
				PaddingV:    6,
				PaddingH:    8,
				Justify:     "between",
				Align:       "center",
				Wrap:        true,
				Surface:     "paper",
				BorderSides: [4]int{0, 0, 1, 0},
				BorderToken: rowBorder,
			},
				liveNode(fmt.Sprintf("profiles.custom_info.%d", i), pluginapi.UINodeColumn, pluginapi.UIContainerProps{
					Gap:  2,
					Grow: true,
				},
					liveNode(fmt.Sprintf("profiles.custom_name.%d", i), pluginapi.UINodeText, pluginapi.UITextProps{
						Text:       safeUIText(cp.Name, 80),
						FontSize:   13,
						FontWeight: 600,
					}),
					liveNode(fmt.Sprintf("profiles.custom_meta.%d", i), pluginapi.UINodeText, pluginapi.UITextProps{
						Text:     safeUIText(meta, 110),
						FontSize: 11,
						Variant:  "muted",
					}),
				),
				liveNode(fmt.Sprintf("profiles.custom_acts.%d", i), pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 4},
					func() pluginapi.UINode {
						id := fmt.Sprintf("btn.profiles_use.%d", i)
						u.profileBtnTargets[id] = cp.ID
						return liveNode(id, pluginapi.UINodeButton, pluginapi.UIButtonProps{
							Label:    u.t("profiles.use"),
							Selected: u.promptProfileID == cp.ID,
							Variant:  "secondary",
						})
					}(),
					func() pluginapi.UINode {
						id := fmt.Sprintf("btn.profiles_edit_custom.%d", i)
						u.profileBtnTargets[id] = cp.ID
						return liveNode(id, pluginapi.UINodeButton, pluginapi.UIButtonProps{
							Label:   u.t("profiles.edit"),
							Variant: "ghost",
						})
					}(),
					func() pluginapi.UINode {
						id := fmt.Sprintf("btn.profiles_del_custom.%d", i)
						u.profileBtnTargets[id] = cp.ID
						return liveNode(id, pluginapi.UINodeButton, pluginapi.UIButtonProps{
							Label:    u.t("profiles.delete"),
							Icon:     "close",
							IconOnly: true,
							Variant:  "ghost",
							Width:    32,
							Height:   32,
							Tooltip:  u.t("profiles.delete"),
						})
					}(),
				),
			))
		}
		nodes = append(nodes, liveNode("profiles.custom_list", pluginapi.UINodeColumn, pluginapi.UIContainerProps{Gap: 4}, rows...))
		return nodes
	}

	d := u.profileDraft
	formTitle := u.t("profiles.custom_new_title")
	if u.profileEditID != "" && strings.TrimSpace(d.Name) != "" {
		formTitle = u.t("profiles.custom_edit_title", d.Name)
	}

	baseURLPlaceholder := "https://api.example.com/v1"
	modelPlaceholder := "model-id (e.g. gpt-image-1)"
	modelLabel := u.t("profiles.model_label")
	switch d.Provider {
	case imgproc.AIProviderCloudflare:
		baseURLPlaceholder = "https://api.cloudflare.com/client/v4/accounts/<id>/ai/run/@cf/..."
		modelPlaceholder = "@cf/black-forest-labs/flux-2-klein-4b"
		modelLabel = u.t("profiles.model_optional_cf")
	case imgproc.AIProviderBFL:
		baseURLPlaceholder = "https://api.bfl.ai"
		modelPlaceholder = "flux-kontext-pro"
	case imgproc.AIProviderOpenAI:
		baseURLPlaceholder = "https://api.openai.com/v1"
		modelPlaceholder = "gpt-image-1"
	case imgproc.AIProviderGemini:
		baseURLPlaceholder = "https://generativelanguage.googleapis.com"
		modelPlaceholder = "gemini-2.5-flash-image"
	}

	hdrNodes := []pluginapi.UINode{
		liveNode("profiles.custom_form_title", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:       safeUIText(formTitle, 100),
			FontSize:   14,
			FontWeight: 700,
			Grow:       true,
		}),
	}
	if len(customProfiles) > 0 {
		hdrNodes = append([]pluginapi.UINode{
			liveNode("btn.profiles_custom_back", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("profiles.back"),
				Icon:    "chevron-left",
				Variant: "ghost",
				Height:  32,
			}),
		}, hdrNodes...)
	}

	formNodes := []pluginapi.UINode{
		liveNode("profiles.custom_form_hdr", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:   8,
			Align: "center",
		}, hdrNodes...),
		liveNode("profiles.name_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("profiles.name_label"),
			FontSize: 11,
			Variant:  "muted",
		}),
		liveNode(fmt.Sprintf("profiles.name.%d", u.profileDraftGen), pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
			Value:       d.Name,
			Placeholder: u.t("profiles.name_ph"),
		}),
		liveNode("profiles.provider", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label: u.t("profiles.provider_label"),
			Value: string(d.Provider),
			Style: "dropdown",
			Options: []pluginapi.SurfaceOption{
				{Value: string(imgproc.AIProviderOpenAICompat), Label: "OpenAI-Compatible"},
				{Value: string(imgproc.AIProviderCloudflare), Label: "Cloudflare Workers AI"},
				{Value: string(imgproc.AIProviderBFL), Label: "BFL FLUX"},
				{Value: string(imgproc.AIProviderOpenAI), Label: "OpenAI"},
				{Value: string(imgproc.AIProviderGemini), Label: "Google Gemini"},
			},
		}),
		liveNode("profiles.base_url_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("profiles.base_url_label"),
			FontSize: 11,
			Variant:  "muted",
		}),
		liveNode(fmt.Sprintf("profiles.base_url.%d", u.profileDraftGen), pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
			Value:       d.BaseURL,
			Placeholder: baseURLPlaceholder,
		}),
	}

	if d.Provider == imgproc.AIProviderOpenAICompat && imgproc.LooksLikeCloudflareWorkersAIURL(d.BaseURL) {
		formNodes = append(formNodes,
			statusBox("profiles.cf_hint", "warning", u.t("profiles.cf_url_hint")),
			liveNode("btn.profiles_switch_cf", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("profiles.cf_switch_btn"),
				Variant: "secondary",
			}),
		)
	}

	formNodes = append(formNodes,
		liveNode("profiles.model_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     modelLabel,
			FontSize: 11,
			Variant:  "muted",
		}),
		liveNode(fmt.Sprintf("profiles.model.%d", u.profileDraftGen), pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
			Value:       d.Model,
			Placeholder: modelPlaceholder,
		}),
		liveNode("profiles.api_key_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     u.t("profiles.api_key_label"),
			FontSize: 11,
			Variant:  "muted",
		}),
		liveNode(fmt.Sprintf("profiles.api_key.%d", u.profileDraftGen), pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
			Value:       d.APIKey,
			Placeholder: u.t("profiles.api_key_ph"),
			Password:    !u.profileShowSecret,
		}),
		liveNode("chk.profiles_show_key", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
			Label:   u.t("profiles.show_key"),
			Checked: u.profileShowSecret,
		}),
		liveNode("chk.profiles_allow_local_http", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
			Label:   u.t("profiles.allow_local_http"),
			Checked: d.AllowLocalHTTP,
		}),
	)

	return []pluginapi.UINode{
		liveNode("profiles.custom_form", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
			Gap:         8,
			Padding:     12,
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 1, 0},
			BorderToken: "quiet",
		}, formNodes...),
	}
}

func (u *LiveUI) buildLocalTabLocked(profiles []imgproc.AIModelProfile) []pluginapi.UINode {
	var localProfiles []imgproc.AIModelProfile
	for _, p := range profiles {
		if p.Mode == "local" {
			localProfiles = append(localProfiles, p)
		}
	}
	opts := u.uniqueSelectOptions(localProfiles, false)

	d := u.profileDraft
	selVal := d.ID
	if u.profileEditID == "" || d.Mode != "local" {
		selVal = ""
	}

	nodes := []pluginapi.UINode{
		liveNode("profiles.local_top_acts", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8, Wrap: true},
			liveNode("profiles.select", pluginapi.UINodeSelect, pluginapi.UISelectProps{
				Label:   u.t("profiles.select_label"),
				Value:   selVal,
				Style:   "dropdown",
				Options: opts,
			}),
			liveNode("btn.profiles_new_local", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("profiles.new_local"),
				Variant: "secondary",
			}),
		),
		statusBox("profiles.local_note", "warning", u.t("profiles.local_hw_note")),
		func() pluginapi.UINode {
			sdLabel := u.t("detect.sdcli_missing")
			sdTone := "warning"
			if sdPath := imgproc.ResolveSDCLIEngine(u.sharedToolsDir, u.dataDir, u.customSDCLIPath); sdPath != "" {
				sdLabel = u.t("detect.sdcli_ready", safeUIText(sdPath, 160))
				sdTone = "success"
			}
			detectLabel := u.t("detect.btn")
			if u.detectingSDCLI {
				detectLabel = u.t("detect.scanning")
			}
			return liveNode("profiles.sdcli_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8, Align: "center", Wrap: true},
				statusBox("profiles.sdcli_status", sdTone, sdLabel),
				liveNode("btn.profiles_detect_sdcli", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    detectLabel,
					Variant:  "secondary",
					Disabled: u.detectingSDCLI,
				}),
			)
		}(),
	}

	if !d.BuiltIn {
		nodes = append(nodes,
			liveNode("profiles.name_lbl", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     u.t("profiles.name_label"),
				FontSize: 11,
				Variant:  "muted",
			}),
			liveNode(fmt.Sprintf("profiles.name.%d", u.profileDraftGen), pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Value:       d.Name,
				Placeholder: u.t("profiles.name_ph"),
			}),
		)
	}

	nodes = append(nodes,
		liveNode("profiles.local_model_path", pluginapi.UINodeFilePicker, pluginapi.UIFilePickerProps{
			Label:      u.t("profiles.model_file"),
			Value:      d.ModelPath,
			Mode:       "open",
			Extensions: []string{"gguf", "safetensors", "ckpt"},
		}),
		liveNode("profiles.local_vae_path", pluginapi.UINodeFilePicker, pluginapi.UIFilePickerProps{
			Label:      u.t("profiles.vae_file"),
			Value:      d.VAEPath,
			Mode:       "open",
			Extensions: []string{"safetensors", "gguf"},
		}),
		liveNode("profiles.local_clipl_path", pluginapi.UINodeFilePicker, pluginapi.UIFilePickerProps{
			Label:      u.t("profiles.clipl_file"),
			Value:      d.ClipLPath,
			Mode:       "open",
			Extensions: []string{"safetensors", "gguf"},
		}),
		liveNode("profiles.local_t5_path", pluginapi.UINodeFilePicker, pluginapi.UIFilePickerProps{
			Label:      u.t("profiles.t5_file"),
			Value:      d.T5XXLPath,
			Mode:       "open",
			Extensions: []string{"safetensors", "gguf"},
		}),
	)

	return nodes
}
