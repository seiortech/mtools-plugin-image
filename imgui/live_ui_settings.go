package imgui

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
	"github.com/seiortech/mtools-sdk/ui/i18n"
)

func (u *LiveUI) Close(ctx context.Context) error {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return nil
	}
	u.closed = true
	if u.previewTimer != nil {
		u.previewTimer.Stop()
		u.previewTimer = nil
	}
	for _, fn := range []context.CancelFunc{
		u.previewCancel,
		u.thumbCancel,
		u.cancelJob,
		u.downloadCancel,
		u.inpaintDownloadCancel,
		u.promptCancel,
		u.promptDownloadCancel,
		u.probeCancel,
		u.detectCancel,
		u.sessionCancel,
	} {
		if fn != nil {
			fn()
		}
	}
	u.previewCancel = nil
	u.thumbCancel = nil
	u.cancelJob = nil
	u.downloadCancel = nil
	u.inpaintDownloadCancel = nil
	u.promptCancel = nil
	u.promptDownloadCancel = nil
	u.probeCancel = nil
	u.detectCancel = nil

	var assetsDir string
	if u.lastSession != nil {
		assetsDir = u.lastSession.AssetsDir()
	}
	toRemove := u.beforeAssets.DrainAll()
	toRemove = append(toRemove, u.thumbAssets.DrainAll()...)
	if u.afterSlotFile != "" {
		toRemove = append(toRemove, u.afterSlotFile)
		u.afterSlotFile = ""
	}
	if u.paletteAsset != "" {
		toRemove = append(toRemove, u.paletteAsset)
		u.paletteAsset = ""
	}
	var promptTempFiles []string
	for p := range u.promptResultFiles {
		promptTempFiles = append(promptTempFiles, p)
	}
	u.promptResultFiles = nil
	u.previewLRU.Clear()
	u.mu.Unlock()

	waitDone := make(chan struct{})
	go func() {
		u.wg.Wait()
		close(waitDone)
	}()
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	select {
	case <-waitDone:
	case <-ctx.Done():
		if u.lastSession != nil {
			u.lastSession.Logger().Warn("close timed out waiting for workers", "component", "liveui")
		}
	}

	removeAssetFiles(assetsDir, toRemove)
	for _, p := range promptTempFiles {
		_ = os.Remove(p)
	}
	imgproc.CloseAISession()
	if u.lastSession != nil {
		u.lastSession.Logger().Info("live ui closed", "component", "liveui")
	}
	return ctx.Err()
}

func (u *LiveUI) Open(ctx context.Context, params pluginapi.UIOpenParams, session *pluginapi.UISession) (pluginapi.UITree, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if session != nil {
		u.lastSession = session
		if u.sessionCtx != nil {
			u.sessionCtx = pluginapi.WithLogger(u.sessionCtx, session.Logger())
		}
	}
	if params.Lang != "" {
		u.lang = i18n.NormalizeLang(params.Lang)
	}
	u.themeMode = normalizeThemeMode(params.Theme)
	u.lastSettings = maps.Clone(params.Settings)
	if af := strings.TrimSpace(params.Settings["app_settings_file"]); af != "" {
		u.appSettingsFile = af
	}
	if pd := strings.TrimSpace(params.Settings[pluginapi.SettingPluginDataDir]); pd != "" && pd != u.dataDir {
		u.dataDir = pd
		u.history = imgproc.NewHistoryStore(pd)
		u.aiProfileStore = imgproc.NewAIProfileStore(pd)
		u.promptProfileID = u.aiProfileStore.DefaultProfileID()
	}
	if u.history != nil {
		u.historyItems = u.history.All()
	}
	u.sharedToolsDir = params.SharedToolsDir()
	if u.sharedToolsDir == "" && session != nil {
		u.sharedToolsDir = session.SharedToolsDir()
	}
	u.initViewportLocked(params.Viewport)
	u.applySettingsLocked(params.Settings)
	u.ensureAIProfileStoreLocked()
	u.refreshAIStatusLocked()
	u.refreshInpaintAIStatusLocked()
	u.refreshLocalPromptStatusLocked()
	u.ensurePaletteAssetLocked(session)
	u.syncSelectedPreviewFromCacheLocked()
	u.rev++
	tree := u.buildTreeLocked()
	if session != nil {
		session.Logger().Info("live ui opened", "component", "liveui", "lang", string(u.lang), "theme", u.themeMode)
	}
	return tree, nil
}

// OpenWithFiles is a helper for tests or initial file preloading.
func (u *LiveUI) OpenWithFiles(ctx context.Context, params pluginapi.UIOpenParams, files []string, session *pluginapi.UISession) (pluginapi.UITree, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if session != nil {
		u.lastSession = session
		if u.sessionCtx != nil {
			u.sessionCtx = pluginapi.WithLogger(u.sessionCtx, session.Logger())
		}
	}
	if params.Lang != "" {
		u.lang = i18n.NormalizeLang(params.Lang)
	}
	u.themeMode = normalizeThemeMode(params.Theme)
	u.lastSettings = maps.Clone(params.Settings)
	if af := strings.TrimSpace(params.Settings["app_settings_file"]); af != "" {
		u.appSettingsFile = af
	}
	if pd := strings.TrimSpace(params.Settings[pluginapi.SettingPluginDataDir]); pd != "" && pd != u.dataDir {
		u.dataDir = pd
		u.history = imgproc.NewHistoryStore(pd)
		u.aiProfileStore = imgproc.NewAIProfileStore(pd)
		u.promptProfileID = u.aiProfileStore.DefaultProfileID()
	}
	if u.history != nil {
		u.historyItems = u.history.All()
	}
	u.sharedToolsDir = params.SharedToolsDir()
	if u.sharedToolsDir == "" && session != nil {
		u.sharedToolsDir = session.SharedToolsDir()
	}
	u.initViewportLocked(params.Viewport)
	u.applySettingsLocked(params.Settings)
	u.ensureAIProfileStoreLocked()
	u.refreshAIStatusLocked()
	u.refreshInpaintAIStatusLocked()
	u.refreshLocalPromptStatusLocked()
	u.ensurePaletteAssetLocked(session)
	if len(files) > 0 {
		u.addPathsLocked(files)
	}
	u.syncSelectedPreviewFromCacheLocked()
	u.rev++
	tree := u.buildTreeLocked()
	if len(u.items) > 0 && session != nil {
		u.scheduleThumbsLocked(session)
		u.schedulePreviewLocked(0, session)
	}
	return tree, nil
}

func (u *LiveUI) initViewportLocked(vp pluginapi.UIViewport) {
	if vp.Width > 0 {
		u.viewportW = float64(vp.Width)
		if u.viewportW < 720 {
			u.stageW = max(280, u.viewportW-32)
		} else {
			railW := float64(u.railWidth)
			if u.railCollapsed {
				railW = 48
			}
			u.stageW = max(320, u.viewportW-railW-48)
		}
		if u.viewportW < 1050 && u.compareMode == "split" {
			u.compareMode = "single"
		}
	}
	if vp.Height > 0 {
		u.viewportH = float64(vp.Height)
		u.stageH = max(320, u.viewportH-120)
	}
}

func (u *LiveUI) applySettingsLocked(settings map[string]string) {
	if settings == nil {
		return
	}
	if v := strings.TrimSpace(settings["output_dir"]); v != "" && !u.outDirDirty {
		if expanded := imgproc.ExpandHomePath(v); expanded != "" {
			u.outDir = filepath.Clean(expanded)
		}
	}
	if v, ok := settings["ai_model_path"]; ok {
		u.customModelPath = strings.TrimSpace(v)
	}
	if v, ok := settings["onnx_runtime_path"]; ok {
		u.customRTPath = strings.TrimSpace(v)
	}
	if v, ok := settings["inpaint_model_path"]; ok {
		u.customInpaintModelPath = strings.TrimSpace(v)
	}
	if v, ok := settings["sd_cli_path"]; ok {
		u.customSDCLIPath = strings.TrimSpace(v)
	}
	if v := strings.TrimSpace(settings["default_quality"]); v != "" && !u.qualityDirty {
		if q, err := strconv.Atoi(v); err == nil && q >= 10 && q <= 100 {
			u.quality = q
		}
	}
	if v := strings.TrimSpace(settings["auto_orient"]); v != "" && !u.autoOrientDirty {
		next := v == "true" || v == "1"
		if next != u.autoOrient {
			u.autoOrient = next
			u.previewLRU.Clear()
		}
	}
	if v := strings.TrimSpace(settings["preserve_icc"]); v != "" && !u.preserveDirty {
		u.preserveICC = v == "true" || v == "1"
	}
}

func parseJSONSettingsInto(raw []byte, dst map[string]string) bool {
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) != nil {
		return false
	}
	for k, v := range parsed {
		switch tv := v.(type) {
		case string:
			dst[k] = tv
		case bool:
			dst[k] = strconv.FormatBool(tv)
		case float64:
			dst[k] = strconv.FormatFloat(tv, 'f', -1, 64)
		}
	}
	return true
}

func isTildePath(p string) bool {
	p = strings.TrimSpace(p)
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

// shouldKeepExpandedDir prevents a disk reload from replacing a host-expanded
// absolute output_dir with an empty value or matching unexpanded tilde path.
func shouldKeepExpandedDir(existing, incoming string) bool {
	existing = strings.TrimSpace(existing)
	if existing == "" || !filepath.IsAbs(existing) {
		return false
	}
	incoming = strings.TrimSpace(incoming)
	if incoming == "" {
		return true
	}
	if !isTildePath(incoming) {
		return false
	}
	suffix := strings.TrimPrefix(filepath.ToSlash(incoming), "~")
	if suffix == "" || suffix == "/" {
		return true
	}
	return strings.HasSuffix(strings.ToLower(filepath.ToSlash(filepath.Clean(existing))), strings.ToLower(suffix))
}

func (u *LiveUI) reloadSettingsFromDiskLocked(session *pluginapi.UISession) {
	merged := make(map[string]string, 12)
	// Preserve host-injected system keys that are not stored in plugin settings.json.
	for _, sysKey := range []string{pluginapi.SettingPluginDataDir, "shared_tools_dir", "app_settings_file", pluginapi.SettingLogLevel} {
		if v, ok := u.lastSettings[sysKey]; ok && v != "" {
			merged[sysKey] = v
		}
	}
	// Read global app_settings_file first (log_level, shared_tools_dir).
	if u.appSettingsFile != "" {
		if raw, err := os.ReadFile(u.appSettingsFile); err == nil {
			parseJSONSettingsInto(raw, merged)
		}
	}
	// Read plugin settings.json on top.
	prevOutDir := u.lastSettings["output_dir"]
	if u.dataDir != "" {
		if raw, err := os.ReadFile(filepath.Join(u.dataDir, "settings.json")); err == nil {
			parseJSONSettingsInto(raw, merged)
		} else if !os.IsNotExist(err) && session != nil {
			session.Logger().Warn("failed reading plugin settings", "component", "liveui", "error", pluginapi.RedactString(err.Error()))
		}
	}
	if shouldKeepExpandedDir(prevOutDir, merged["output_dir"]) {
		merged["output_dir"] = prevOutDir
	}
	if sd := strings.TrimSpace(merged["shared_tools_dir"]); sd != "" {
		u.sharedToolsDir = imgproc.ExpandHomePath(sd)
	}
	u.lastSettings = merged
	u.applySettingsLocked(merged)
	u.ensureAIProfileStoreLocked()
	u.refreshAIStatusLocked()
	u.refreshInpaintAIStatusLocked()
	u.refreshLocalPromptStatusLocked()
	if session != nil && merged[pluginapi.SettingLogLevel] != "" {
		session.SetLogLevel(merged[pluginapi.SettingLogLevel])
	}
	if session != nil {
		session.Logger().Debug("settings reloaded", "component", "liveui")
	}
}

// Event processes user interactions and triggers re-renders via session.Render.
// Heavy decode/encode work never blocks Event; it runs on coalesced background workers.
