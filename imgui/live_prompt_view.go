package imgui

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func isProfileLoopbackHost(rawURL string, allowLocalHTTP bool) bool {
	if !allowLocalHTTP {
		return false
	}
	pu, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(pu.Hostname()))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func (u *LiveUI) uniqueSelectOptions(profiles []imgproc.AIModelProfile, withTag bool) []pluginapi.SurfaceOption {
	opts := make([]pluginapi.SurfaceOption, 0, len(profiles))
	seen := make(map[string]int, len(profiles))
	for _, pr := range profiles {
		lbl := pr.Name
		if withTag {
			switch {
			case pr.Mode == "local":
				lbl = fmt.Sprintf("[Local] %s", pr.Name)
			case pr.BuiltIn && pr.Provider == imgproc.AIProviderOpenAI:
				status := u.t("profiles.key_needed_suffix")
				if strings.TrimSpace(pr.APIKey) != "" {
					status = u.t("profiles.ready_suffix")
				}
				lbl = fmt.Sprintf("[OpenAI] %s · %s", pr.Name, status)
			case pr.BuiltIn && pr.Provider == imgproc.AIProviderGemini:
				status := u.t("profiles.key_needed_suffix")
				if strings.TrimSpace(pr.APIKey) != "" {
					status = u.t("profiles.ready_suffix")
				}
				lbl = fmt.Sprintf("[Gemini] %s · %s", pr.Name, status)
			default:
				if strings.TrimSpace(pr.APIKey) == "" && !isProfileLoopbackHost(pr.BaseURL, pr.AllowLocalHTTP) {
					lbl = fmt.Sprintf("[Custom] %s · %s", pr.Name, u.t("profiles.key_needed_suffix"))
				} else {
					lbl = fmt.Sprintf("[Custom] %s", pr.Name)
				}
			}
		}
		lbl = safeUIText(lbl, 110)
		if cnt, exists := seen[lbl]; exists {
			seen[lbl] = cnt + 1
			lbl = safeUIText(fmt.Sprintf("%s (%d)", lbl, cnt+1), 120)
		} else {
			seen[lbl] = 1
		}
		opts = append(opts, pluginapi.SurfaceOption{
			Value: pr.ID,
			Label: lbl,
		})
	}
	return opts
}

func (u *LiveUI) buildAIPromptControlsLocked() []pluginapi.UINode {
	store := u.ensureAIProfileStoreLocked()
	profiles := store.List()
	opts := u.uniqueSelectOptions(profiles, true)

	activeProfile, _ := u.activePromptProfileLocked()
	var nodes []pluginapi.UINode

	nodes = append(nodes,
		liveNode("edit.prompt_profile", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label:    u.t("prompt.model_label"),
			Value:    activeProfile.ID,
			Style:    "dropdown",
			Options:  opts,
			Disabled: u.promptRunning || u.promptDownloading,
		}),
		liveNode("prompt.profile_bar", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Wrap: true},
			liveNode("btn.prompt_profiles", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("prompt.manage_profiles"),
				Variant:  "secondary",
				Disabled: u.promptRunning || u.promptDownloading,
			}),
		),
	)

	if activeProfile.Mode == "api" {
		host := activeProfile.BaseURL
		if pu, err := url.Parse(activeProfile.BaseURL); err == nil && pu.Host != "" {
			host = pu.Host
		}
		isLoopback := isProfileLoopbackHost(activeProfile.BaseURL, activeProfile.AllowLocalHTTP)
		if activeProfile.BuiltIn && strings.TrimSpace(activeProfile.APIKey) == "" {
			providerName := "OpenAI"
			quickPH := u.t("prompt.quick_key_ph_openai")
			if activeProfile.Provider == imgproc.AIProviderGemini {
				providerName = "Google Gemini"
				quickPH = u.t("prompt.quick_key_ph_gemini")
			}
			nodes = append(nodes,
				liveNode("prompt.quick_key_card", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
					Gap:         6,
					Padding:     10,
					Surface:     "paper",
					BorderSides: [4]int{0, 0, 2, 4},
					BorderToken: "accent",
				},
					liveNode("prompt.quick_key_msg", pluginapi.UINodeText, pluginapi.UITextProps{
						Text:     safeUIText(u.t("prompt.api_key_required", providerName), 200),
						FontSize: 12,
					}),
					liveNode(fmt.Sprintf("prompt.quick_key.%d", u.profileDraftGen), pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
						Value:       u.promptQuickKeyDraft,
						Placeholder: quickPH,
						Password:    true,
						Disabled:    u.promptRunning || u.promptDownloading,
					}),
					liveNode("prompt.quick_key_acts", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Wrap: true},
						liveNode("btn.prompt_quick_key_save", pluginapi.UINodeButton, pluginapi.UIButtonProps{
							Label:    u.t("prompt.save_key"),
							Variant:  "primary",
							Disabled: u.promptRunning || u.promptDownloading,
						}),
						liveNode("btn.prompt_set_key", pluginapi.UINodeButton, pluginapi.UIButtonProps{
							Label:    u.t("prompt.manage_all"),
							Variant:  "ghost",
							Disabled: u.promptRunning || u.promptDownloading,
						}),
					),
				),
			)
		} else if !activeProfile.BuiltIn && strings.TrimSpace(activeProfile.APIKey) == "" && !isLoopback {
			nodes = append(nodes,
				statusBox("prompt.api_key_missing", "accent", u.t("prompt.api_key_required", activeProfile.Name)),
				liveNode("btn.prompt_set_key", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("prompt.edit_profile"),
					Variant: "primary",
				}),
			)
		} else {
			nodes = append(nodes, liveNode("prompt.privacy_note", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     safeUIText(u.t("prompt.privacy_api", host), 256),
				Variant:  "muted",
				FontSize: 12,
			}))
		}
		if activeProfile.Provider == imgproc.AIProviderCloudflare {
			cfModel := activeProfile.Model
			if strings.TrimSpace(cfModel) == "" {
				if idx := strings.Index(strings.ToLower(activeProfile.BaseURL), "/ai/run/@"); idx >= 0 {
					cfModel = activeProfile.BaseURL[idx+len("/ai/run/"):]
				}
			}
			if imgproc.IsCloudflareTextToImageModel(cfModel) {
				nodes = append(nodes, statusBox("prompt.cf_t2i_note", "warning", u.t("prompt.cf_text2img_note")))
			}
		}
	} else if activeProfile.Mode == "local" {
		u.refreshLocalPreflightLocked(activeProfile)
		nodes = append(nodes, u.buildLocalRequirementsCardLocked(activeProfile))
		if !u.sdCLIFound || !u.localModelReady {
			dlActs := []pluginapi.UINode{}
			if activeProfile.BuiltIn {
				dlActs = append(dlActs, liveNode("btn.prompt_dl_local", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:    u.t("prompt.dl_local"),
					Variant:  "primary",
					Disabled: u.promptDownloading || u.promptRunning,
				}))
			}
			dlActs = append(dlActs,
				liveNode("btn.prompt_locate_sdcli", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("prompt.locate_sdcli"),
					Variant: "secondary",
					PickFile: &pluginapi.UIFilePickerProps{
						Label: u.t("prompt.locate_sdcli"),
						Mode:  "open",
					},
				}),
				liveNode("btn.prompt_locate_model", pluginapi.UINodeButton, pluginapi.UIButtonProps{
					Label:   u.t("prompt.locate_model"),
					Variant: "secondary",
					PickFile: &pluginapi.UIFilePickerProps{
						Label:      u.t("prompt.locate_model"),
						Mode:       "open",
						Extensions: []string{"gguf", "safetensors", "ckpt"},
					},
				}),
			)
			nodes = append(nodes, liveNode("prompt.local_setup_acts", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Wrap: true}, dlActs...))
		}
	}

	if u.promptErr != "" {
		nodes = append(nodes, statusBox("prompt.err_box", "danger", safeUIText(u.promptErr, 256)))
	}
	if u.promptRunning || u.promptDownloading {
		nodes = append(nodes,
			liveNode("prompt.progress", pluginapi.UINodeProgress, pluginapi.UIProgressProps{
				Done:  float64(u.promptProgressDone),
				Total: float64(max(u.promptProgressTotal, 1)),
				Label: safeUIText(u.promptProgressMsg, 120),
			}),
			liveNode("btn.prompt_cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:   u.t("prompt.cancel"),
				Variant: "danger",
			}),
		)
	}

	nodes = append(nodes,
		liveNode("edit.prompt_text", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
			Value:       u.promptText,
			Placeholder: u.t("prompt.placeholder"),
			Multiline:   true,
			Lines:       3,
			MaxLines:    6,
			Disabled:    u.promptRunning,
		}),
		liveNode("edit.prompt_scope", pluginapi.UINodeSelect, pluginapi.UISelectProps{
			Label: u.t("prompt.scope_label"),
			Value: boolString(u.promptMaskMode, "mask", "whole"),
			Options: []pluginapi.SurfaceOption{
				{Value: "whole", Label: u.t("prompt.scope_whole")},
				{Value: "mask", Label: u.t("prompt.scope_mask")},
			},
			Disabled: u.promptRunning,
		}),
	)

	if u.promptMaskMode {
		if !activeProfile.SupportsMask {
			nodes = append(nodes, statusBox("prompt.mask_note", "warning", u.t("prompt.mask_composite_note")))
		}
		nodes = append(nodes,
			liveNode("slider.edit_brush_size", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("edit.brush_size", u.editBrushSize),
				Value:       float64(u.editBrushSize),
				Min:         4,
				Max:         120,
				Step:        2,
				ValueSuffix: " px",
			}),
			liveNode("slider.prompt_feather", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("prompt.feather", u.promptFeatherPx),
				Value:       float64(u.promptFeatherPx),
				Min:         0,
				Max:         32,
				Step:        1,
				ValueSuffix: " px",
			}),
			liveNode("chk.edit_mask_eraser", pluginapi.UINodeToggle, pluginapi.UIToggleProps{
				Label:   u.t("edit.mask_eraser"),
				Checked: u.editMaskEraser,
			}),
			liveNode("btn.prompt_mask_clear", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("edit.mask_clear"),
				Variant:  "ghost",
				Disabled: len(u.pendingPromptMaskStrokes) == 0 || u.promptRunning,
			}),
		)
	}

	nodes = append(nodes,
		liveNode("btn.prompt_adv_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   boolString(u.promptShowAdvanced, u.t("prompt.adv_hide"), u.t("prompt.adv_show")),
			Variant: "ghost",
		}),
	)
	if u.promptShowAdvanced {
		nodes = append(nodes,
			liveNode("edit.prompt_neg", pluginapi.UINodeTextInput, pluginapi.UITextInputProps{
				Value:       u.promptNegText,
				Placeholder: u.t("prompt.neg_placeholder"),
				Disabled:    u.promptRunning,
			}),
			liveNode("slider.prompt_strength", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label:       u.t("prompt.strength", u.promptStrength),
				Value:       float64(u.promptStrength),
				Min:         10,
				Max:         100,
				Step:        5,
				ValueSuffix: " %",
			}),
			liveNode("slider.prompt_steps", pluginapi.UINodeSlider, pluginapi.UISliderProps{
				Label: u.t("prompt.steps", u.promptSteps),
				Value: float64(u.promptSteps),
				Min:   5,
				Max:   50,
				Step:  1,
			}),
		)
	}

	canApply := !u.promptRunning && !u.promptDownloading && !u.running && strings.TrimSpace(u.promptText) != ""
	if activeProfile.Mode == "local" && (!u.sdCLIFound || !u.localModelReady) {
		canApply = false
	}
	actionRow := []pluginapi.UINode{
		liveNode("btn.prompt_apply", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("prompt.apply"),
			Icon:     "wand",
			Variant:  "primary",
			Disabled: !canApply,
		}),
	}
	if it := u.currentItemLocked(); it != nil {
		ops := it.Edits.ActiveOps()
		if len(ops) > 0 && ops[len(ops)-1].Kind == imgproc.EditOpAIPrompt {
			actionRow = append(actionRow, liveNode("btn.prompt_regen", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    u.t("prompt.regen"),
				Variant:  "secondary",
				Disabled: u.promptRunning || u.promptDownloading || u.running,
			}))
		}
	}
	nodes = append(nodes, liveNode("prompt.actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 8, Wrap: true}, actionRow...))

	return nodes
}

func boolString(b bool, tVal, fVal string) string {
	if b {
		return tVal
	}
	return fVal
}

func (u *LiveUI) buildLocalRequirementsCardLocked(p imgproc.AIModelProfile) pluginapi.UINode {
	rep := u.localPreflight
	reqs := rep.Requirements

	borderTok := "warning"
	statusVariant := "warning"
	statusLabel := u.t("local_warn.tier_rec_warn")
	switch rep.Tier {
	case imgproc.PreflightOK:
		statusVariant = "success"
		statusLabel = u.t("local_warn.tier_ok")
	case imgproc.PreflightBelowMinimum:
		borderTok = "danger"
		statusVariant = "danger"
		statusLabel = u.t("local_warn.tier_min_fail")
	}

	ramStr := "?"
	if rep.Hardware.RAMKnown {
		ramStr = fmt.Sprintf("%.1f GB", float64(rep.Hardware.TotalRAMBytes)/(1024*1024*1024))
	}
	diskStr := "?"
	if rep.Hardware.DiskKnown {
		diskStr = fmt.Sprintf("%.1f GB", float64(rep.Hardware.FreeDiskBytes)/(1024*1024*1024))
	}

	toggleLbl := u.t("local_warn.details_show")
	if u.localReqsExpanded {
		toggleLbl = u.t("local_warn.details_hide")
	}

	children := []pluginapi.UINode{
		liveNode("prompt.local_summary_row", pluginapi.UINodeRow, pluginapi.UIContainerProps{
			Gap:     6,
			Justify: "between",
			Align:   "center",
		},
			liveNode("prompt.local_dev", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        safeUIText(fmt.Sprintf("%s RAM · %s free — %s", ramStr, diskStr, statusLabel), 200),
				FontSize:    11,
				FontWeight:  600,
				Variant:     statusVariant,
				TabularNums: true,
				Grow:        true,
			}),
			liveNode("btn.local_reqs_toggle", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    toggleLbl,
				Variant:  "ghost",
				Height:   28,
				Selected: u.localReqsExpanded,
			}),
		),
	}
	if u.localReqsExpanded {
		children = append(children,
			liveNode("prompt.local_min", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     safeUIText(fmt.Sprintf("Min: %d GB RAM · %s · %d GB disk", reqs.Minimum.RAMGB, reqs.Minimum.GPU, reqs.Minimum.DiskGB), 200),
				FontSize: 11,
				Variant:  "muted",
			}),
			liveNode("prompt.local_rec", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:     safeUIText(fmt.Sprintf("Rec: %d GB RAM · %s · %d GB disk (%s)", reqs.Recommended.RAMGB, reqs.Recommended.GPU, reqs.Recommended.DiskGB, reqs.Recommended.EstTime), 200),
				FontSize: 11,
				Variant:  "muted",
			}),
		)
		if reqs.DownloadSizeGB > 0 && (!u.sdCLIFound || !u.localModelReady) {
			children = append(children, liveNode("prompt.local_dl_sz", pluginapi.UINodeText, pluginapi.UITextProps{
				Text:        safeUIText(fmt.Sprintf("Download: ~%.1f GB", reqs.DownloadSizeGB), 120),
				FontSize:    11,
				Variant:     "muted",
				TabularNums: true,
			}))
		}
	}
	if rep.DiskBlockedForDownload {
		children = append(children, liveNode("prompt.local_disk_err", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     safeUIText(u.t("local_warn.disk_short", rep.MissingDiskGB), 200),
			FontSize: 11,
			Variant:  "danger",
		}))
	}
	return liveNode("prompt.local_reqs_card", pluginapi.UINodeColumn, pluginapi.UIContainerProps{
		Gap:         4,
		Padding:     8,
		Surface:     "paper",
		BorderSides: [4]int{0, 0, 1, 3},
		BorderToken: borderTok,
	}, children...)
}

func (u *LiveUI) buildLocalWarningDialogLocked() pluginapi.UINode {
	p, _ := u.activePromptProfileLocked()
	rep := u.localPreflight
	reqs := rep.Requirements

	ramStr := "?"
	if rep.Hardware.RAMKnown {
		ramStr = fmt.Sprintf("%.1f GB", float64(rep.Hardware.TotalRAMBytes)/(1024*1024*1024))
	}
	diskStr := "?"
	if rep.Hardware.DiskKnown {
		diskStr = fmt.Sprintf("%.1f GB", float64(rep.Hardware.FreeDiskBytes)/(1024*1024*1024))
	}

	body := []pluginapi.UINode{
		statusBox("local_warn.banner", "warning", u.t("local_warn.modal_body")),
		liveNode("local_warn.min_row", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     safeUIText(fmt.Sprintf("Minimum: %d GB RAM · %s · %d GB free disk (%s)", reqs.Minimum.RAMGB, reqs.Minimum.GPU, reqs.Minimum.DiskGB, reqs.Minimum.EstTime), 240),
			FontSize: 12,
		}),
		liveNode("local_warn.rec_row", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:     safeUIText(fmt.Sprintf("Recommended: %d GB RAM · %s · %d GB free disk (%s)", reqs.Recommended.RAMGB, reqs.Recommended.GPU, reqs.Recommended.DiskGB, reqs.Recommended.EstTime), 240),
			FontSize: 12,
		}),
		liveNode("local_warn.dev_row", pluginapi.UINodeText, pluginapi.UITextProps{
			Text:        safeUIText(fmt.Sprintf("This device: %s RAM · %s free disk · %d CPU threads", ramStr, diskStr, rep.Hardware.CPUCores), 240),
			FontSize:    12,
			FontWeight:  600,
			TabularNums: true,
		}),
	}
	if rep.DiskBlockedForDownload && u.localWarnPendingAction == "download" {
		body = append(body, statusBox("local_warn.disk_block", "danger", u.t("local_warn.disk_short", rep.MissingDiskGB)))
	}

	confirmDisabled := u.localWarnPendingAction == "download" && rep.DiskBlockedForDownload
	body = append(body, liveNode("local_warn.actions", pluginapi.UINodeRow, pluginapi.UIContainerProps{
		Gap:     8,
		Justify: "end",
		Wrap:    true,
	},
		liveNode("btn.prompt_local_warn_cancel", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("prompt.cancel"),
			Variant: "secondary",
		}),
		liveNode("btn.prompt_local_warn_use_api", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:   u.t("local_warn.use_api"),
			Variant: "ghost",
		}),
		liveNode("btn.prompt_local_warn_confirm", pluginapi.UINodeButton, pluginapi.UIButtonProps{
			Label:    u.t("local_warn.confirm"),
			Variant:  "primary",
			Disabled: confirmDisabled,
		}),
	))

	return liveNode("prompt.local_warn_dialog", pluginapi.UINodeDialog, pluginapi.UIDialogProps{
		Title:       u.t("local_warn.modal_title"),
		Subtitle:    safeUIText(p.Name, 120),
		Open:        true,
		Blocking:    false,
		Width:       520,
		BorderWidth: 3,
		Shadow:      [2]int{6, 6},
		Padding:     16,
	}, body...)
}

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
