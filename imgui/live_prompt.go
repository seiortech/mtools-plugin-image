package imgui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) initPromptDefaults() {
	u.promptProfileID = imgproc.DefaultAPIProfileID
	u.promptStrength = 75
	u.promptFeatherPx = 6
	u.promptSteps = 20
	u.promptResultFiles = make(map[string]struct{})
}

func (u *LiveUI) ensureAIProfileStoreLocked() *imgproc.AIProfileStore {
	if u.aiProfileStore == nil {
		u.aiProfileStore = imgproc.NewAIProfileStore(u.dataDir)
		u.promptProfileID = u.aiProfileStore.DefaultProfileID()
	}
	return u.aiProfileStore
}

func (u *LiveUI) activePromptProfileLocked() (imgproc.AIModelProfile, bool) {
	store := u.ensureAIProfileStoreLocked()
	if p, ok := store.Get(u.promptProfileID); ok {
		return p, true
	}
	list := store.List()
	if len(list) == 0 {
		return imgproc.AIModelProfile{}, false
	}
	u.promptProfileID = list[0].ID
	return list[0], true
}

func (u *LiveUI) refreshLocalPromptStatusLocked() {
	u.sdCLIFound = imgproc.ResolveSDCLIEngine(u.sharedToolsDir, u.dataDir, u.customSDCLIPath) != ""
	p, ok := u.activePromptProfileLocked()
	if !ok || p.Mode != "local" {
		return
	}
	_, u.localModelReady = imgproc.ResolveLocalPromptModelFiles(u.sharedToolsDir, u.dataDir, p)
	u.refreshLocalPreflightLocked(p)
}

func (u *LiveUI) refreshLocalPreflightLocked(p imgproc.AIModelProfile) {
	targetRoot := u.sharedToolsDir
	if targetRoot == "" {
		targetRoot = u.dataDir
	}
	needsDownload := !u.sdCLIFound || !u.localModelReady
	hw := imgproc.ProbeSystemHardware(targetRoot)
	reqs := p.EffectiveLocalRequirements()
	u.localPreflight = imgproc.EvaluateLocalPreflight(reqs, hw, needsDownload)
}

func baseProfileNodeID(id string) string {
	for _, prefix := range []string{
		"profiles.name",
		"profiles.base_url",
		"profiles.model",
		"profiles.api_key",
		"profiles.openai_key",
		"profiles.gemini_key",
		"prompt.quick_key",
	} {
		if id == prefix {
			return id
		}
		if strings.HasPrefix(id, prefix+".") {
			rest := id[len(prefix)+1:]
			if rest != "" {
				digits := true
				for i := 0; i < len(rest); i++ {
					if rest[i] < '0' || rest[i] > '9' {
						digits = false
						break
					}
				}
				if digits {
					return prefix
				}
			}
		}
	}
	return id
}

func (u *LiveUI) openProfileEditorLocked(id string) {
	u.openProfilesModalLocked("", id)
}

func (u *LiveUI) openProfilesModalLocked(tab, selectID string) {
	store := u.ensureAIProfileStoreLocked()
	u.profilesModalOpen = true
	u.profileFormErr = ""
	u.profileFormSavedMsg = ""
	u.profileShowSecret = false
	u.profileShowOpenAIKey = false
	u.profileShowGeminiKey = false
	u.profileOpenAIKeyDraft = store.ProviderKey(imgproc.AIProviderOpenAI)
	u.profileGeminiKeyDraft = store.ProviderKey(imgproc.AIProviderGemini)

	var target imgproc.AIModelProfile
	hasTarget := false
	if selectID != "" {
		target, hasTarget = store.Get(selectID)
	}
	if !hasTarget {
		target, hasTarget = u.activePromptProfileLocked()
	}

	if tab == "" {
		if hasTarget {
			switch {
			case target.Mode == "local":
				tab = "local"
			case !target.BuiltIn:
				tab = "custom"
			default:
				tab = "presets"
			}
		} else {
			tab = "presets"
		}
	}
	u.profilesModalTab = tab

	switch tab {
	case "custom":
		if selectID != "" && hasTarget && !target.BuiltIn && target.Mode == "api" {
			u.profileEditID = target.ID
			u.profileDraft = target
			u.profilesCustomFormOpen = true
		} else {
			u.profilesCustomFormOpen = u.countCustomAPIProfilesLocked() == 0
			u.newCustomAPIDraftLocked()
			return
		}
	case "local":
		if hasTarget && target.Mode == "local" {
			u.profileEditID = target.ID
			u.profileDraft = target
		} else {
			u.selectFirstLocalProfileLocked()
		}
	default:
		if hasTarget {
			u.profileEditID = target.ID
			u.profileDraft = target
		}
	}
	u.profileDraftGen++
}

func (u *LiveUI) countCustomAPIProfilesLocked() int {
	n := 0
	for _, p := range u.ensureAIProfileStoreLocked().List() {
		if !p.BuiltIn && p.Mode == "api" {
			n++
		}
	}
	return n
}

func (u *LiveUI) selectFirstLocalProfileLocked() {
	store := u.ensureAIProfileStoreLocked()
	for _, p := range store.List() {
		if p.Mode == "local" {
			u.profileEditID = p.ID
			u.profileDraft = p
			return
		}
	}
	u.newCustomLocalDraftLocked()
}

func (u *LiveUI) newCustomAPIDraftLocked() {
	u.profileEditID = ""
	u.profileFormErr = ""
	u.profileFormSavedMsg = ""
	u.profileShowSecret = false
	u.profileDraftGen++
	u.profileDraft = imgproc.AIModelProfile{
		ID:           fmt.Sprintf("custom-%d", time.Now().UnixNano()),
		Mode:         "api",
		Provider:     imgproc.AIProviderOpenAICompat,
		SupportsMask: true,
	}
}

func (u *LiveUI) newCustomLocalDraftLocked() {
	u.profileEditID = ""
	u.profileFormErr = ""
	u.profileFormSavedMsg = ""
	u.profileShowSecret = false
	u.profileDraftGen++
	u.profileDraft = imgproc.AIModelProfile{
		ID:           fmt.Sprintf("local-%d", time.Now().UnixNano()),
		Name:         "Custom Local Model",
		Mode:         "local",
		Provider:     imgproc.AIProviderLocalSDCPP,
		SupportsMask: true,
		DefaultSteps: 20,
		DefaultCFG:   7.5,
	}
}

func (u *LiveUI) saveProviderKeyLocked(provider imgproc.AIProviderKind, key string) {
	store := u.ensureAIProfileStoreLocked()
	if err := store.SetProviderKey(provider, key); err != nil {
		u.profileFormErr = mapImgprocError(u, err)
		return
	}
	u.profileFormErr = ""
	u.promptErr = ""
	u.profileDraftGen++
	if strings.TrimSpace(key) == "" {
		u.profileFormSavedMsg = u.t("profiles.key_cleared")
	} else {
		u.profileFormSavedMsg = u.t("profiles.key_saved")
	}
}

func (u *LiveUI) saveInlineQuickKeyLocked() bool {
	p, ok := u.activePromptProfileLocked()
	if !ok || !p.BuiltIn || p.Mode != "api" {
		return false
	}
	trimmed := strings.TrimSpace(u.promptQuickKeyDraft)
	if trimmed == "" {
		u.promptErr = u.t("prompt.err_missing_key")
		return false
	}
	store := u.ensureAIProfileStoreLocked()
	if err := store.SetProviderKey(p.Provider, trimmed); err != nil {
		u.promptErr = mapImgprocError(u, err)
		return false
	}
	u.promptQuickKeyDraft = ""
	u.promptErr = ""
	u.profileDraftGen++
	u.statusMsg = u.t("profiles.key_saved")
	return true
}

func (u *LiveUI) handlePromptEventLocked(event pluginapi.UIEvent, session *pluginapi.UISession) (handled bool, shouldRender bool, previewDelay time.Duration) {
	previewDelay = -1
	it := u.currentItemLocked()

	node := baseProfileNodeID(event.Node)
	switch node {
	case "edit.prompt_profile":
		u.ensureAIProfileStoreLocked()
		if p, ok := u.aiProfileStore.Get(event.Value); ok {
			u.promptProfileID = p.ID
			_ = u.aiProfileStore.SetDefault(p.ID)
			u.promptErr = ""
			u.promptQuickKeyDraft = ""
			u.profileDraftGen++
			if p.DefaultSteps > 0 {
				u.promptSteps = p.DefaultSteps
			}
			u.refreshLocalPromptStatusLocked()
		}
		return true, true, -1

	case "prompt.quick_key":
		if event.Kind == pluginapi.UIEventSubmit {
			u.saveInlineQuickKeyLocked()
			return true, true, -1
		}
		u.promptQuickKeyDraft = event.Value
		return true, false, -1

	case "btn.prompt_quick_key_save":
		u.saveInlineQuickKeyLocked()
		return true, true, -1

	case "edit.prompt_text":
		wasEmpty := strings.TrimSpace(u.promptText) == ""
		hadErr := u.promptErr != ""
		u.promptText = event.Value
		u.promptErr = ""
		nowEmpty := strings.TrimSpace(u.promptText) == ""
		return true, (wasEmpty != nowEmpty) || hadErr, -1

	case "edit.prompt_neg":
		u.promptNegText = event.Value
		return true, false, -1

	case "edit.prompt_scope":
		u.promptMaskMode = event.Value == "mask"
		return true, true, -1

	case "slider.prompt_strength":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.promptStrength = clampInt(int(v), 10, 100)
		}
		return true, true, -1

	case "slider.prompt_feather":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.promptFeatherPx = clampInt(int(v), 0, 32)
		}
		return true, true, -1

	case "slider.prompt_steps":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.promptSteps = clampInt(int(v), 5, 50)
		}
		return true, true, -1

	case "btn.prompt_adv_toggle":
		u.promptShowAdvanced = !u.promptShowAdvanced
		return true, true, -1

	case "btn.prompt_mask_clear":
		u.pendingPromptMaskStrokes = nil
		return true, true, -1

	case "btn.prompt_profiles", "btn.prompt_set_key":
		u.openProfilesModalLocked("", u.promptProfileID)
		return true, true, -1

	case "btn.prompt_add_custom":
		u.openProfilesModalLocked("custom", "")
		return true, true, -1

	case "btn.prompt_locate_sdcli":
		if p := strings.TrimSpace(event.Value); p != "" {
			u.customSDCLIPath = p
			u.refreshLocalPromptStatusLocked()
			return true, true, -1
		}
		return true, false, -1

	case "btn.prompt_locate_model":
		if path := strings.TrimSpace(event.Value); path != "" {
			if p, ok := u.activePromptProfileLocked(); ok && p.Mode == "local" {
				if p.BuiltIn {
					_ = u.aiProfileStore.SetPresetOverride(p.ID, imgproc.AIProfileOverride{ModelPath: path})
				} else {
					p.ModelPath = path
					_ = u.aiProfileStore.UpsertCustom(p)
				}
				u.refreshLocalPromptStatusLocked()
				return true, true, -1
			}
		}
		return true, false, -1

	case "btn.prompt_dl_local":
		if u.promptDownloading || u.promptRunning {
			return true, false, -1
		}
		p, ok := u.activePromptProfileLocked()
		if !ok || p.Mode != "local" {
			return true, false, -1
		}
		u.refreshLocalPromptStatusLocked()
		if !u.aiProfileStore.IsLocalAcknowledged(p.ID) || u.localPreflight.DiskBlockedForDownload {
			u.localWarnOpen = true
			u.localWarnPendingAction = "download"
			return true, true, -1
		}
		u.startLocalPromptDownloadLocked(p, session)
		return true, true, -1

	case "btn.prompt_apply", "btn.prompt_regen":
		if u.promptRunning || u.promptDownloading || u.running || it == nil {
			return true, false, -1
		}
		if event.Node == "btn.prompt_regen" {
			ops := it.Edits.ActiveOps()
			if len(ops) > 0 && ops[len(ops)-1].Kind == imgproc.EditOpAIPrompt && ops[len(ops)-1].AIPrompt != nil {
				last := ops[len(ops)-1].AIPrompt
				if u.promptText == "" {
					u.promptText = last.Prompt
				}
			}
		}
		if strings.TrimSpace(u.promptText) == "" {
			u.promptErr = u.t("prompt.err_empty")
			return true, true, -1
		}
		p, ok := u.activePromptProfileLocked()
		if !ok {
			u.promptErr = u.t("prompt.err_no_profile")
			return true, true, -1
		}
		if p.Mode == "local" {
			u.refreshLocalPromptStatusLocked()
			if !u.aiProfileStore.IsLocalAcknowledged(p.ID) {
				u.localWarnOpen = true
				u.localWarnPendingAction = "apply"
				return true, true, -1
			}
		}
		u.startPromptEditLocked(p, it, session)
		return true, true, -1

	case "btn.prompt_cancel":
		if u.promptCancel != nil {
			u.promptCancel()
		}
		if u.promptDownloadCancel != nil {
			u.promptDownloadCancel()
		}
		return true, true, -1

	// Local Hardware Warning Modal events
	case "prompt.local_warn_dialog":
		if event.Kind == pluginapi.UIEventClose {
			u.localWarnOpen = false
			u.localWarnPendingAction = ""
			return true, true, -1
		}
		return true, false, -1

	case "btn.prompt_local_warn_cancel":
		u.localWarnOpen = false
		u.localWarnPendingAction = ""
		return true, true, -1

	case "btn.prompt_local_warn_use_api":
		u.localWarnOpen = false
		u.localWarnPendingAction = ""
		u.promptProfileID = imgproc.DefaultAPIProfileID
		u.promptErr = ""
		return true, true, -1

	case "btn.prompt_local_warn_confirm":
		p, ok := u.activePromptProfileLocked()
		if !ok || p.Mode != "local" {
			u.localWarnOpen = false
			return true, true, -1
		}
		u.refreshLocalPromptStatusLocked()
		if u.localWarnPendingAction == "download" && u.localPreflight.DiskBlockedForDownload {
			return true, true, -1
		}
		_ = u.ensureAIProfileStoreLocked().MarkLocalAcknowledged(p.ID)
		action := u.localWarnPendingAction
		u.localWarnOpen = false
		u.localWarnPendingAction = ""
		switch action {
		case "download":
			u.startLocalPromptDownloadLocked(p, session)
		case "apply":
			if it != nil {
				u.startPromptEditLocked(p, it, session)
			}
		}
		return true, true, -1

	// AI Profiles Modal events
	case "prompt.profiles_dialog":
		if event.Kind == pluginapi.UIEventClose {
			u.profilesModalOpen = false
			u.profileFormErr = ""
			u.profileFormSavedMsg = ""
			return true, true, -1
		}
		return true, false, -1

	case "btn.profiles_close":
		u.profilesModalOpen = false
		u.profileFormErr = ""
		u.profileFormSavedMsg = ""
		return true, true, -1

	case "profiles.tabs":
		switch event.Value {
		case "presets", "custom", "local":
			u.profilesModalTab = event.Value
			u.profileFormErr = ""
			u.profileFormSavedMsg = ""
			switch u.profilesModalTab {
			case "custom":
				u.profilesCustomFormOpen = u.countCustomAPIProfilesLocked() == 0
				if u.profileDraft.BuiltIn || u.profileDraft.Mode != "api" {
					u.newCustomAPIDraftLocked()
				} else {
					u.profileDraftGen++
				}
			case "local":
				if u.profileDraft.Mode != "local" {
					u.selectFirstLocalProfileLocked()
				}
				u.profileDraftGen++
			default:
				u.profileDraftGen++
			}
			return true, true, -1
		}
		return true, false, -1

	case "profiles.openai_key":
		if event.Kind == pluginapi.UIEventSubmit {
			u.saveProviderKeyLocked(imgproc.AIProviderOpenAI, u.profileOpenAIKeyDraft)
			return true, true, -1
		}
		u.profileOpenAIKeyDraft = event.Value
		return true, false, -1

	case "chk.profiles_show_openai_key":
		u.profileShowOpenAIKey = !u.profileShowOpenAIKey
		return true, true, -1

	case "btn.profiles_save_openai_key":
		u.saveProviderKeyLocked(imgproc.AIProviderOpenAI, u.profileOpenAIKeyDraft)
		return true, true, -1

	case "btn.profiles_clear_openai_key":
		u.profileOpenAIKeyDraft = ""
		u.saveProviderKeyLocked(imgproc.AIProviderOpenAI, "")
		return true, true, -1

	case "profiles.gemini_key":
		if event.Kind == pluginapi.UIEventSubmit {
			u.saveProviderKeyLocked(imgproc.AIProviderGemini, u.profileGeminiKeyDraft)
			return true, true, -1
		}
		u.profileGeminiKeyDraft = event.Value
		return true, false, -1

	case "chk.profiles_show_gemini_key":
		u.profileShowGeminiKey = !u.profileShowGeminiKey
		return true, true, -1

	case "btn.profiles_save_gemini_key":
		u.saveProviderKeyLocked(imgproc.AIProviderGemini, u.profileGeminiKeyDraft)
		return true, true, -1

	case "btn.profiles_clear_gemini_key":
		u.profileGeminiKeyDraft = ""
		u.saveProviderKeyLocked(imgproc.AIProviderGemini, "")
		return true, true, -1

	case "profiles.select":
		u.openProfilesModalLocked("", event.Value)
		return true, true, -1

	case "btn.profiles_new_api":
		u.profilesModalTab = "custom"
		u.profilesCustomFormOpen = true
		u.newCustomAPIDraftLocked()
		return true, true, -1

	case "btn.profiles_custom_back":
		u.profilesCustomFormOpen = false
		u.profileFormErr = ""
		u.profileFormSavedMsg = ""
		return true, true, -1

	case "btn.profiles_new_local":
		u.profilesModalTab = "local"
		u.newCustomLocalDraftLocked()
		return true, true, -1

	case "profiles.name":
		u.profileDraft.Name = event.Value
		return true, false, -1

	case "profiles.provider":
		u.profileDraft.Provider = imgproc.AIProviderKind(event.Value)
		u.profileFormErr = ""
		u.profileFormSavedMsg = ""
		return true, true, -1

	case "profiles.base_url":
		wasCF := imgproc.LooksLikeCloudflareWorkersAIURL(u.profileDraft.BaseURL)
		u.profileDraft.BaseURL = event.Value
		nowCF := imgproc.LooksLikeCloudflareWorkersAIURL(u.profileDraft.BaseURL)
		return true, u.profileDraft.Provider == imgproc.AIProviderOpenAICompat && wasCF != nowCF, -1

	case "btn.profiles_switch_cf":
		u.profileDraft.Provider = imgproc.AIProviderCloudflare
		u.profileFormErr = ""
		return true, true, -1

	case "profiles.model":
		u.profileDraft.Model = event.Value
		return true, false, -1

	case "profiles.api_key":
		u.profileDraft.APIKey = event.Value
		return true, false, -1

	case "chk.profiles_show_key":
		u.profileShowSecret = !u.profileShowSecret
		return true, true, -1

	case "chk.profiles_allow_local_http":
		u.profileDraft.AllowLocalHTTP = !u.profileDraft.AllowLocalHTTP
		return true, true, -1

	case "profiles.local_model_path":
		u.profileDraft.ModelPath = strings.TrimSpace(event.Value)
		return true, true, -1

	case "profiles.local_vae_path":
		u.profileDraft.VAEPath = strings.TrimSpace(event.Value)
		return true, true, -1

	case "profiles.local_clipl_path":
		u.profileDraft.ClipLPath = strings.TrimSpace(event.Value)
		return true, true, -1

	case "profiles.local_t5_path":
		u.profileDraft.T5XXLPath = strings.TrimSpace(event.Value)
		return true, true, -1

	case "btn.profiles_save":
		store := u.ensureAIProfileStoreLocked()
		u.profileFormErr = ""
		u.profileFormSavedMsg = ""
		if u.profileDraft.BuiltIn {
			ov := imgproc.AIProfileOverride{
				ModelPath: strings.TrimSpace(u.profileDraft.ModelPath),
				VAEPath:   strings.TrimSpace(u.profileDraft.VAEPath),
				ClipLPath: strings.TrimSpace(u.profileDraft.ClipLPath),
				T5XXLPath: strings.TrimSpace(u.profileDraft.T5XXLPath),
			}
			if err := store.SetPresetOverride(u.profileDraft.ID, ov); err != nil {
				u.profileFormErr = mapImgprocError(u, err)
				return true, true, -1
			}
			u.promptProfileID = u.profileDraft.ID
		} else {
			u.profileDraft.Name = strings.TrimSpace(u.profileDraft.Name)
			u.profileDraft.BaseURL = strings.TrimSpace(u.profileDraft.BaseURL)
			u.profileDraft.Model = strings.TrimSpace(u.profileDraft.Model)
			u.profileDraft.APIKey = strings.TrimSpace(u.profileDraft.APIKey)
			if err := store.UpsertCustom(u.profileDraft); err != nil {
				u.profileFormErr = mapImgprocError(u, err)
				return true, true, -1
			}
			u.promptProfileID = u.profileDraft.ID
		}
		_ = store.SetDefault(u.promptProfileID)
		u.promptErr = ""
		u.profilesModalOpen = false
		u.refreshLocalPromptStatusLocked()
		return true, true, -1

	case "btn.profiles_delete":
		if !u.profileDraft.BuiltIn && u.profileEditID != "" {
			_ = u.ensureAIProfileStoreLocked().DeleteCustom(u.profileEditID)
			u.promptProfileID = u.aiProfileStore.DefaultProfileID()
			u.profilesModalOpen = false
			u.refreshLocalPromptStatusLocked()
			return true, true, -1
		}
		return true, false, -1

	default:
		resolveTarget := func() string {
			if id := strings.TrimSpace(event.Value); id != "" {
				return id
			}
			if u.profileBtnTargets != nil {
				return u.profileBtnTargets[event.Node]
			}
			return ""
		}
		switch {
		case strings.HasPrefix(event.Node, "btn.profiles_use."):
			id := resolveTarget()
			store := u.ensureAIProfileStoreLocked()
			if p, ok := store.Get(id); ok {
				u.promptProfileID = p.ID
				_ = store.SetDefault(p.ID)
				u.promptErr = ""
				u.promptQuickKeyDraft = ""
				if p.DefaultSteps > 0 {
					u.promptSteps = p.DefaultSteps
				}
				u.profilesModalOpen = false
				u.refreshLocalPromptStatusLocked()
				return true, true, -1
			}
		case strings.HasPrefix(event.Node, "btn.profiles_edit_custom."):
			id := resolveTarget()
			u.openProfilesModalLocked("custom", id)
			return true, true, -1
		case strings.HasPrefix(event.Node, "btn.profiles_del_custom."):
			id := resolveTarget()
			store := u.ensureAIProfileStoreLocked()
			if err := store.DeleteCustom(id); err == nil {
				if u.countCustomAPIProfilesLocked() == 0 {
					u.profilesCustomFormOpen = true
				}
				if u.profileEditID == id {
					u.newCustomAPIDraftLocked()
				} else {
					u.profileDraftGen++
				}
				if u.promptProfileID == id {
					u.promptProfileID = store.DefaultProfileID()
				}
				u.refreshLocalPromptStatusLocked()
				return true, true, -1
			}
		}
	}

	return false, false, -1
}

func (u *LiveUI) startPromptEditLocked(p imgproc.AIModelProfile, it *imgproc.ImageItem, session *pluginapi.UISession) {
	u.promptJobSeq++
	jobID := u.promptJobSeq
	pCtx, pCancel := context.WithCancel(u.sessionCtx)
	u.promptRunning = true
	u.promptJobID = jobID
	u.promptCancel = pCancel
	u.promptErr = ""
	u.promptProgressDone = 0
	u.promptProgressTotal = 100
	u.promptProgressMsg = u.t("prompt.starting")

	var strokes []imgproc.MaskStroke
	if u.promptMaskMode && len(u.pendingPromptMaskStrokes) > 0 {
		strokes = make([]imgproc.MaskStroke, len(u.pendingPromptMaskStrokes))
		for i, st := range u.pendingPromptMaskStrokes {
			cp := st
			cp.Points = append([]imgproc.PointNorm(nil), st.Points...)
			strokes[i] = cp
		}
	}

	itemCopy := *it
	itemCopy.Edits = it.Edits.Clone()
	promptText := strings.TrimSpace(u.promptText)
	negText := strings.TrimSpace(u.promptNegText)
	strength := float64(u.promptStrength) / 100.0
	featherPx := u.promptFeatherPx
	steps := u.promptSteps
	autoFill := u.editAutoFillLoops
	sdCLI := u.customSDCLIPath
	sharedDir := u.sharedToolsDir
	dataDir := u.dataDir
	inpaintSpec := imgproc.InpaintAISpec{
		ModelPath:      u.customInpaintModelPath,
		RuntimePath:    u.customRTPath,
		DataDir:        u.dataDir,
		SharedToolsDir: u.sharedToolsDir,
	}
	var assetsDir string
	if session != nil {
		assetsDir = session.AssetsDir()
	}

	u.wg.Add(1)
	go u.runPromptEditJob(pCtx, jobID, p, itemCopy, strokes, autoFill, featherPx, promptText, negText, strength, steps, sdCLI, sharedDir, dataDir, assetsDir, inpaintSpec, session)
}

func (u *LiveUI) runPromptEditJob(
	ctx context.Context,
	jobID uint64,
	profile imgproc.AIModelProfile,
	item imgproc.ImageItem,
	strokes []imgproc.MaskStroke,
	autoFill bool,
	featherPx int,
	promptText, negText string,
	strength float64,
	steps int,
	sdCLI, sharedDir, dataDir, assetsDir string,
	inpaintSpec imgproc.InpaintAISpec,
	session *pluginapi.UISession,
) {
	defer u.wg.Done()
	if session != nil {
		session.Logger().Info("ai prompt edit started", "component", "ai_prompt", "mode", profile.Mode, "provider", string(profile.Provider), "model", profile.Model, "masked", len(strokes) > 0)
	}

	var resultPath string
	var runErr error

	srcImg, _, err := imgproc.DecodeImage(item.Path, 0, 0)
	if err != nil {
		runErr = err
	} else {
		workImg := imgproc.ApplyRotateCropResize(srcImg, item.Crop, item.RotateDeg, item.FlipH, imgproc.ResizeSpec{Mode: imgproc.ResizeNone})
		baseNRGBA, aerr := imgproc.ApplyEditStack(ctx, workImg, item.Edits, inpaintSpec)
		if aerr != nil {
			runErr = aerr
		} else {
			var mask []uint8
			if len(strokes) > 0 {
				bw, bh := baseNRGBA.Bounds().Dx(), baseNRGBA.Bounds().Dy()
				mask = imgproc.BuildMaskFromStrokes(bw, bh, strokes, autoFill, 2)
			}
			res, perr := imgproc.RunPromptEdit(ctx, imgproc.PromptEditRequest{
				Profile:        profile,
				Source:         baseNRGBA,
				Mask:           mask,
				FeatherPx:      featherPx,
				Prompt:         promptText,
				NegativePrompt: negText,
				Strength:       strength,
				Steps:          steps,
				Seed:           time.Now().Unix() & 0x7fffffff,
				SDCLIPath:      sdCLI,
				SharedToolsDir: sharedDir,
				DataDir:        dataDir,
			}, func(done, total float64, msg string) {
				u.mu.Lock()
				if u.promptJobID == jobID {
					u.promptProgressDone = int(done)
					u.promptProgressTotal = max(int(total), 1)
					u.promptProgressMsg = msg
				}
				u.mu.Unlock()
				u.renderThrottled(session, false)
			})
			if perr != nil {
				runErr = perr
			} else {
				composited := imgproc.CompositePromptResult(baseNRGBA, res.Image, mask, featherPx)
				resultDir := assetsDir
				if resultDir == "" {
					resultDir = os.TempDir()
				}
				aiDir := filepath.Join(resultDir, "ai_results")
				_ = os.MkdirAll(aiDir, 0o755)
				fileName := fmt.Sprintf("prompt_%d.png", jobID)
				fullPath := filepath.Join(aiDir, fileName)
				if pngBytes, eerr := encodeFastPNG(composited); eerr != nil {
					runErr = eerr
				} else if werr := writeAssetAtomic(aiDir, fileName, pngBytes); werr != nil {
					runErr = werr
				} else {
					resultPath = fullPath
				}
			}
		}
	}

	u.mu.Lock()
	if u.promptJobID != jobID {
		u.mu.Unlock()
		if resultPath != "" {
			_ = os.Remove(resultPath)
		}
		return
	}
	u.promptRunning = false
	u.promptCancel = nil
	u.promptProgressMsg = ""

	var schedulePreview bool
	if runErr != nil {
		if resultPath != "" {
			_ = os.Remove(resultPath)
		}
		if errors.Is(runErr, context.Canceled) {
			u.statusMsg = u.t("status.canceled")
			if session != nil {
				session.Logger().Info("ai prompt edit canceled", "component", "ai_prompt")
			}
		} else {
			u.promptErr = mapImgprocError(u, runErr)
			if session != nil {
				session.Logger().Error("ai prompt edit failed", "component", "ai_prompt", "error", pluginapi.RedactString(runErr.Error()))
			}
		}
	} else {
		if u.promptResultFiles == nil {
			u.promptResultFiles = make(map[string]struct{})
		}
		u.promptResultFiles[resultPath] = struct{}{}
		if cur := u.currentItemLocked(); cur != nil && cur.Path == item.Path {
			lbl := promptText
			if len(lbl) > 22 {
				lbl = lbl[:19] + "..."
			}
			cur.Edits.Push(imgproc.EditOp{
				ID:    u.nextEditOpIDLocked(),
				Kind:  imgproc.EditOpAIPrompt,
				Label: "AI: " + lbl,
				AIPrompt: &imgproc.AIPromptOp{
					Prompt:         promptText,
					NegativePrompt: negText,
					ProfileID:      profile.ID,
					Provider:       string(profile.Provider),
					Model:          profile.Model,
					Strength:       strength,
					Strokes:        strokes,
					AutoFillLoops:  autoFill,
					FeatherPx:      featherPx,
					ResultPath:     resultPath,
				},
			})
			u.pendingPromptMaskStrokes = nil
			u.statusMsg = u.t("prompt.done")
			schedulePreview = true
			if session != nil {
				session.Logger().Info("ai prompt edit applied", "component", "ai_prompt", "model", profile.Model)
			}
		}
	}
	if schedulePreview && session != nil {
		u.schedulePreviewLocked(0, session)
	}
	u.mu.Unlock()
	u.renderThrottled(session, true)
}

func (u *LiveUI) startLocalPromptDownloadLocked(p imgproc.AIModelProfile, session *pluginapi.UISession) {
	dlCtx, dlCancel := context.WithCancel(u.sessionCtx)
	u.promptDownloading = true
	u.promptDownloadCancel = dlCancel
	u.promptErr = ""
	u.promptProgressDone = 0
	u.promptProgressTotal = 100
	u.promptProgressMsg = u.t("prompt.downloading_local")

	sharedDir := u.sharedToolsDir
	if sharedDir == "" && session != nil {
		sharedDir = session.SharedToolsDir()
	}
	dataDir := u.dataDir
	customSD := u.customSDCLIPath

	u.wg.Add(1)
	go func() {
		defer u.wg.Done()
		targetRoot := sharedDir
		if targetRoot == "" {
			targetRoot = dataDir
		}
		modelsDir := filepath.Join(targetRoot, "models")
		var dlErr error

		if imgproc.ResolveSDCLIEngine(sharedDir, dataDir, customSD) == "" {
			_, dlErr = imgproc.FetchSDCLIEngine(dlCtx, modelsDir, imgproc.ModelFetcherConfig{}, func(done, total float64, msg string) {
				u.mu.Lock()
				u.promptProgressDone = int(done * 0.2)
				u.promptProgressTotal = 100
				u.promptProgressMsg = msg
				u.mu.Unlock()
				u.renderThrottled(session, false)
			})
		}
		if dlErr == nil {
			if _, ok := imgproc.ResolveLocalPromptModelFiles(sharedDir, dataDir, p); !ok && p.BuiltIn {
				dlErr = imgproc.FetchLocalPromptModel(dlCtx, targetRoot, p, imgproc.ModelFetcherConfig{}, func(done, total float64, msg string) {
					u.mu.Lock()
					u.promptProgressDone = int(20 + done*0.8)
					u.promptProgressTotal = 100
					u.promptProgressMsg = msg
					u.mu.Unlock()
					u.renderThrottled(session, false)
				})
			}
		}

		u.mu.Lock()
		u.promptDownloading = false
		u.promptDownloadCancel = nil
		u.promptProgressMsg = ""
		if dlErr != nil {
			if errors.Is(dlErr, context.Canceled) {
				u.statusMsg = u.t("status.canceled")
			} else {
				u.promptErr = mapImgprocError(u, dlErr)
				if session != nil {
					session.Logger().Error("local prompt download failed", "component", "ai_prompt", "error", pluginapi.RedactString(dlErr.Error()))
				}
			}
		} else {
			u.refreshLocalPromptStatusLocked()
			u.statusMsg = u.t("prompt.local_ready")
		}
		u.mu.Unlock()
		u.renderThrottled(session, true)
	}()
}
