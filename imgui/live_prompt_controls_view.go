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
		nodes = append(nodes,
			statusBox("prompt.sdcli_status", sdTone, sdLabel),
		)
		dlActs := []pluginapi.UINode{
			liveNode("btn.prompt_detect_sdcli", pluginapi.UINodeButton, pluginapi.UIButtonProps{
				Label:    detectLabel,
				Variant:  "secondary",
				Disabled: u.detectingSDCLI || u.promptDownloading || u.promptRunning,
			}),
		}
		if !u.sdCLIFound || !u.localModelReady {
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
		}
		nodes = append(nodes, liveNode("prompt.local_setup_acts", pluginapi.UINodeRow, pluginapi.UIContainerProps{Gap: 6, Wrap: true}, dlActs...))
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
