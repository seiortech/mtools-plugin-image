package imgui

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
	"github.com/seiortech/mtools-sdk/ui/i18n"
)

//go:embed locales/*.json
var localesFS embed.FS

const (
	defaultStageW          = 740.0
	defaultStageH          = 620.0
	previewBitmapMaxDim    = 960
	minPreviewZoom         = 0.5
	maxPreviewZoom         = 2.5
	maxFullscreenZoom      = 3.0
	defaultRailWidth       = float32(360)
	maxPreviewCacheEntries = 16
	maxPreviewCacheBytes   = int64(64 << 20)
	maxBeforeAssetsOnDisk  = 16
	maxThumbAssetsOnDisk   = 24
	queuePageSize          = 40
	progressRenderInterval = 100 * time.Millisecond
)

// LiveUI implements pluginapi.LiveUI for the Image Utility plugin.
type LiveUI struct {
	mu       sync.Mutex
	renderMu sync.Mutex
	rev      uint64
	assetSeq uint64
	catalog  *i18n.Catalog
	lang     i18n.Lang
	dataDir  string
	history  *imgproc.HistoryStore

	sessionCtx     context.Context
	sessionCancel  context.CancelFunc
	closed         bool
	wg             sync.WaitGroup
	lastSession    *pluginapi.UISession
	lastSettings    map[string]string
	appSettingsFile string
	sharedToolsDir  string
	themeMode       string
	aiModelFound    bool
	aiRuntimeFound  bool
	aiModelReady    bool
	historySeq      uint64
	outDirDirty     bool
	qualityDirty    bool
	autoOrientDirty bool
	preserveDirty   bool

	activeTab     string // "compress", "resize_crop", "strip_exif", "remove_bg"
	items         []imgproc.ImageItem
	selectedIdx   int
	queuePage     int
	railWidth     float32
	railCollapsed bool

	// Viewport & zoom state for responsive preview sizing
	viewportW          float64
	viewportH          float64
	stageW             float64
	stageH             float64
	viewportFromScroll bool
	previewZoom        float64

	// Fullscreen preview overlay state
	fullscreenOpen       bool
	fullscreenMode       string // "both", "after", "before"
	fullscreenZoom       float64
	fsStageW             float64
	fsStageH             float64
	fsViewportFromScroll bool
	fsBeforeW            float64
	fsBeforeH            float64
	fsAfterW             float64
	fsAfterH             float64

	// Sidebar & modal disclosure state
	queueExpanded          bool
	compressShowAdvanced   bool
	bgShowAdvanced         bool
	stripShowAdvanced      bool
	localReqsExpanded      bool
	profilesCustomFormOpen bool

	// Bounded preview bitmap LRU and managed on-disk asset filenames
	previewLRU       *previewLRU
	beforeAssets     *diskAssetLRU
	thumbAssets      *diskAssetLRU
	beforePreview    string
	beforeW          float64
	beforeH          float64
	afterPreview     string
	afterW           float64
	afterH           float64
	afterImgW        float64
	afterImgH        float64
	afterSummary     string
	afterTransparent bool
	afterSlotFile    string

	// Serialized async preview, thumbnail, and batch-probe worker state
	previewGen           uint64
	previewTimer         *time.Timer
	previewWorkerRunning bool
	previewPending       bool
	previewCancel        context.CancelFunc
	thumbWorkerRunning   bool
	thumbPending         bool
	thumbCancel          context.CancelFunc
	probeCancel          context.CancelFunc
	probeGen             uint64
	probing              bool

	// Preview UX & per-item batch outcome tracking (Wave 5)
	compareMode        string // "split" | "single"
	peekOriginal       bool
	applyEditsToExport bool
	itemOutcomes       map[string]batchOutcome

	// Compress & Convert settings
	compressMode  string // "convert", "compress_only"
	targetFormat  imgproc.ImageFormat
	quality       int
	maxSizePreset string // "none", "500kb", "1mb", "2mb", "5mb"
	autoDownscale bool
	skipIfLarger  bool

	// Resize & Crop settings
	resizeMode imgproc.ResizeMode
	resizeW    string
	resizeH    string
	resizePct  string
	cropAspect string // "free", "1:1", "4:3", "16:9", "3:2"

	// EXIF Stripper settings
	losslessStrip bool
	preserveICC   bool
	autoOrient    bool
	overwrite     bool

	// Background Remover settings
	bgMode           imgproc.BGRemoveMode
	bgTolerance      int
	bgFeather        int
	bgFill           string // "transparent", "white", "sage", "solid", "gradient", "image"
	bgColorHex       string
	bgGradHex2       string
	bgGradAngle      int
	bgImagePath      string
	bgImageBlur      int
	bgKeyHex         string
	bgKeyEyedropper  bool
	bgColorErr       string
	bgDecontaminate  bool
	bgEdgeShift      int
	showModelManager bool
	customModelPath  string
	customRTPath     string

	// Edit & Erase Studio state
	editTool               string
	editCompare            bool
	editHoldOriginal       bool
	editColorHex           string
	editColorInput         string
	editColorErr           string
	editColor2Hex          string
	editGradAngle          int
	editBgImagePath        string
	editBgBlur             int
	editEyedropper         bool
	editBrushSize          int
	editOpacity            int
	editBrushMode          imgproc.BrushMode
	editInpaintEngine      imgproc.InpaintEngine
	editAutoFillLoops      bool
	editAutoErase          bool
	editMaskEraser         bool
	pendingMaskStrokes     []imgproc.MaskStroke
	inpaintModelFound      bool
	inpaintRuntimeFound    bool
	inpaintModelReady      bool
	downloadingInpaint     bool
	customInpaintModelPath string
	inpaintPreset          imgproc.InpaintModelPreset
	inpaintDownloadCancel  context.CancelFunc
	editFillMode           string
	editFillTolerance      int
	editFillErase          bool
	editRedactMode         imgproc.RedactMode
	editRedactRegion       string
	editRedactStrength     int
	editShapeKind          imgproc.ShapeKind
	editShapeStroke        int
	editShapeFilled        bool
	editClonePicking       bool
	editCloneSrc           *imgproc.PointNorm
	editTextSelectedID     string
	editTextDraft          string
	editTextFont           imgproc.FontStyle
	editTextSize           int
	editTextHasBox         bool
	editTextBoxHex         string
	editTextOutline        bool
	editOpSeq              uint64
	editCalloutNext        int
	editPreviewErr         string
	paletteAsset           string

	// AI Prompt Editing state
	aiProfileStore           *imgproc.AIProfileStore
	promptProfileID          string
	promptText               string
	promptNegText            string
	promptMaskMode           bool
	pendingPromptMaskStrokes []imgproc.MaskStroke
	promptStrength           int
	promptFeatherPx          int
	promptSteps              int
	promptShowAdvanced       bool
	promptRunning            bool
	promptJobSeq             uint64
	promptJobID              uint64
	promptCancel             context.CancelFunc
	promptProgressDone       int
	promptProgressTotal      int
	promptProgressMsg        string
	promptErr                string
	promptDownloading        bool
	promptDownloadCancel     context.CancelFunc
	customSDCLIPath          string
	sdCLIFound               bool
	localModelReady          bool
	localPreflight           imgproc.LocalPreflightReport
	localWarnOpen            bool
	localWarnPendingAction   string
	profilesModalOpen        bool
	profilesModalTab         string // "presets", "custom", "local"
	profileEditID            string
	profileDraft             imgproc.AIModelProfile
	profileDraftGen          uint64
	profileShowSecret        bool
	profileOpenAIKeyDraft    string
	profileGeminiKeyDraft    string
	profileShowOpenAIKey     bool
	profileShowGeminiKey     bool
	profileFormErr           string
	profileFormSavedMsg      string
	promptQuickKeyDraft      string
	profileBtnTargets        map[string]string
	promptResultFiles        map[string]struct{}

	// Output & Job state
	outDir             string
	suffix             string
	running            bool
	downloadingAI      bool
	progressDone       int
	progressTotal      int
	progressMsg        string
	lastProgressRender time.Time
	statusMsg          string
	errorMsg           string
	lastOutPath        string
	cancelJob          context.CancelFunc
	downloadCancel     context.CancelFunc
}

// NewLiveUI constructs an Image Utility LiveUI controller.
func NewLiveUI(dataDir string) (*LiveUI, error) {
	cat, err := i18n.NewCatalogFromFS(localesFS, "locales")
	if err != nil {
		return nil, fmt.Errorf("load locales: %w", err)
	}
	sCtx, sCancel := context.WithCancel(context.Background())
	u := &LiveUI{
		catalog:        cat,
		lang:           i18n.LangEN,
		dataDir:        dataDir,
		history:        imgproc.NewHistoryStore(dataDir),
		sessionCtx:     sCtx,
		sessionCancel:  sCancel,
		themeMode:      "light",
		activeTab:      "compress",
		railWidth:      defaultRailWidth,
		stageW:         defaultStageW,
		stageH:         defaultStageH,
		previewZoom:    1.0,
		fullscreenMode: "both",
		fullscreenZoom: 1.0,
		previewLRU:     newPreviewLRU(maxPreviewCacheEntries, maxPreviewCacheBytes),
		beforeAssets:   newDiskAssetLRU(maxBeforeAssetsOnDisk),
		thumbAssets:    newDiskAssetLRU(maxThumbAssetsOnDisk),
		compressMode:   "convert",
		targetFormat:   imgproc.FormatWebP,
		quality:        82,
		maxSizePreset:  "none",
		autoDownscale:  true,
		skipIfLarger:   true,
		resizeMode:     imgproc.ResizeNone,
		resizeW:        "1920",
		resizeH:        "1080",
		resizePct:      "50",
		cropAspect:     "free",
		losslessStrip:  true,
		preserveICC:    true,
		autoOrient:     true,
		bgMode:         imgproc.BGRemoveCornerFlood,
		bgTolerance:    24,
		bgFeather:      2,
		bgFill:         "transparent",
		bgColorHex:     "#FFFFFF",
		bgGradHex2:     "#4A5D45",
		bgGradAngle:    45,
		bgKeyHex:       "#FFFFFF",
		compareMode:    "split",
		editCalloutNext: 1,
		itemOutcomes:   make(map[string]batchOutcome),
		suffix:         "_out",
	}
	u.initEditDefaults()
	u.initPromptDefaults()
	return u, nil
}

type eventOutcome struct {
	handled        bool
	shouldRender   bool
	previewDelay   time.Duration // < 0 means do not schedule preview
	scheduleThumbs bool
	removeAssets   []string
	alreadyHandled bool // handler unlocked u.mu and took ownership of async launch/render
}

func handledOutcome(render bool, delay time.Duration) eventOutcome {
	return eventOutcome{handled: true, shouldRender: render, previewDelay: delay}
}

func (u *LiveUI) resetTransientEditStateLocked() {
	u.pendingMaskStrokes = nil
	u.pendingPromptMaskStrokes = nil
	u.promptErr = ""
	u.editClonePicking = false
	u.editCloneSrc = nil
	u.editEyedropper = false
	u.bgKeyEyedropper = false
	u.editHoldOriginal = false
	u.editTextSelectedID = ""
	u.editPreviewErr = ""
}

func mapImgprocError(u *LiveUI, err error) string {
	if err == nil {
		return ""
	}
	tr := func(key string) string {
		if u != nil {
			return u.t(key)
		}
		return key
	}
	switch {
	case errors.Is(err, imgproc.ErrMissingAIModel):
		return tr("bg.ai_missing_title")
	case errors.Is(err, imgproc.ErrMissingInpaintModel):
		return tr("inpaint.ai_missing_title")
	case errors.Is(err, imgproc.ErrInvalidAIModel):
		return tr("inpaint.err_invalid_model")
	case errors.Is(err, imgproc.ErrImageTooLarge):
		return tr("err.image_too_large")
	case errors.Is(err, imgproc.ErrUnsupportedFormat):
		return tr("err.unsupported_format")
	case errors.Is(err, imgproc.ErrInvalidOutputDir):
		return tr("err.invalid_output_dir")
	case errors.Is(err, imgproc.ErrTargetUnreachable):
		return tr("err.target_unreachable")
	case errors.Is(err, imgproc.ErrEmptyPrompt):
		return tr("prompt.err_empty")
	case errors.Is(err, imgproc.ErrMissingAIProfile):
		return tr("prompt.err_no_profile")
	case errors.Is(err, imgproc.ErrMissingAPIKey):
		return tr("prompt.err_missing_key")
	case errors.Is(err, imgproc.ErrInvalidEndpointURL):
		return tr("prompt.err_invalid_url")
	case errors.Is(err, imgproc.ErrAIProviderAuth):
		return tr("prompt.err_auth")
	case errors.Is(err, imgproc.ErrAIProviderRateLimit):
		return tr("prompt.err_rate_limit")
	case errors.Is(err, imgproc.ErrMissingLocalEngine):
		return tr("prompt.err_missing_sdcli")
	case errors.Is(err, imgproc.ErrMissingLocalModel):
		return tr("prompt.err_missing_local_model")
	case errors.Is(err, imgproc.ErrMissingAIResult):
		return tr("prompt.err_missing_result")
	case errors.Is(err, imgproc.ErrInsufficientDiskSpace):
		return tr("prompt.err_disk_space")
	case errors.Is(err, imgproc.ErrAIProviderFailed):
		return pluginapi.RedactString(err.Error())
	default:
		return pluginapi.RedactString(err.Error())
	}
}

// Close cancels all active workers/jobs, removes managed temporary assets, and releases ONNX sessions.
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

func (u *LiveUI) t(key string, args ...any) string {
	if u.catalog == nil {
		return key
	}
	if len(args) > 0 {
		return u.catalog.Tf(u.lang, key, args...)
	}
	return u.catalog.T(u.lang, key)
}

func normalizeThemeMode(theme string) string {
	if strings.EqualFold(strings.TrimSpace(theme), "dark") {
		return "dark"
	}
	return "light"
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Open initializes state from launch params and settings and returns the initial UITree.
func (u *LiveUI) Open(ctx context.Context, params pluginapi.UIOpenParams, session *pluginapi.UISession) (pluginapi.UITree, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if session != nil {
		u.lastSession = session
	}
	if params.Lang != "" {
		u.lang = i18n.NormalizeLang(params.Lang)
	}
	u.themeMode = normalizeThemeMode(params.Theme)
	u.lastSettings = cloneStringMap(params.Settings)
	if af := strings.TrimSpace(params.Settings["app_settings_file"]); af != "" {
		u.appSettingsFile = af
	}
	if pd := strings.TrimSpace(params.Settings[pluginapi.SettingPluginDataDir]); pd != "" && pd != u.dataDir {
		u.dataDir = pd
		u.history = imgproc.NewHistoryStore(pd)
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
	}
	if params.Lang != "" {
		u.lang = i18n.NormalizeLang(params.Lang)
	}
	u.themeMode = normalizeThemeMode(params.Theme)
	u.lastSettings = cloneStringMap(params.Settings)
	if af := strings.TrimSpace(params.Settings["app_settings_file"]); af != "" {
		u.appSettingsFile = af
	}
	if pd := strings.TrimSpace(params.Settings[pluginapi.SettingPluginDataDir]); pd != "" && pd != u.dataDir {
		u.dataDir = pd
		u.history = imgproc.NewHistoryStore(pd)
		u.aiProfileStore = imgproc.NewAIProfileStore(pd)
		u.promptProfileID = u.aiProfileStore.DefaultProfileID()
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
func (u *LiveUI) Event(ctx context.Context, event pluginapi.UIEvent, session *pluginapi.UISession) error {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return nil
	}
	if session != nil {
		u.lastSession = session
	}
	u.errorMsg = ""
	shouldRender := true
	var previewDelay time.Duration = -1 // < 0 means no background preview needed
	var toRemoveAssets []string
	var assetsDir string
	if session != nil {
		assetsDir = session.AssetsDir()
	}

	switch event.Node {
	case "root":
		if event.Kind == pluginapi.UIEventView {
			var w, h int
			if _, err := fmt.Sscanf(strings.TrimSpace(event.Value), "%dx%d", &w, &h); err == nil && w > 0 && h > 0 {
				u.viewportW = float64(w)
				u.viewportH = float64(h)
				if !u.viewportFromScroll {
					if u.viewportW < 720 {
						u.stageW = max(280, u.viewportW-32)
					} else {
						railW := float64(u.railWidth)
						if u.railCollapsed {
							railW = 48
						}
						u.stageW = max(320, u.viewportW-railW-48)
					}
					u.stageH = max(320, u.viewportH-120)
				}
				if !u.fsViewportFromScroll {
					u.fsStageW = max(480, u.viewportW-32)
					u.fsStageH = max(400, u.viewportH-80)
				}
				if u.viewportW < 1050 && u.compareMode == "split" {
					u.compareMode = "single"
				}
				u.recalcPreviewDisplayBoundsLocked()
			} else {
				shouldRender = false
			}
		} else {
			shouldRender = false
		}

	case "settings":
		if event.Kind == pluginapi.UIEventChange {
			u.reloadSettingsFromDiskLocked(session)
			if len(u.items) > 0 {
				u.syncSelectedPreviewFromCacheLocked()
				previewDelay = 15 * time.Millisecond
			}
		} else {
			shouldRender = false
		}

	case "root.col":
		if event.Kind == pluginapi.UIEventShortcut {
			switch event.Value {
			case "Cmd+Z", "Ctrl+Z":
				if u.activeTab == "edit" {
					_, shouldRender, previewDelay = u.handleEditEventLocked(pluginapi.UIEvent{Node: "btn.edit_undo", Kind: pluginapi.UIEventClick}, session)
				} else {
					shouldRender = false
				}
			case "Cmd+Shift+Z", "Ctrl+Shift+Z", "Ctrl+Y":
				if u.activeTab == "edit" {
					_, shouldRender, previewDelay = u.handleEditEventLocked(pluginapi.UIEvent{Node: "btn.edit_redo", Kind: pluginapi.UIEventClick}, session)
				} else {
					shouldRender = false
				}
			case "[":
				if u.activeTab == "edit" {
					u.editBrushSize = max(4, u.editBrushSize-8)
				} else {
					shouldRender = false
				}
			case "]":
				if u.activeTab == "edit" {
					u.editBrushSize = min(120, u.editBrushSize+8)
				} else {
					shouldRender = false
				}
			case "Enter":
				if u.activeTab == "edit" && u.editTool == "eraser" && len(u.pendingMaskStrokes) > 0 {
					_, shouldRender, previewDelay = u.handleEditEventLocked(pluginapi.UIEvent{Node: "btn.edit_erase_apply", Kind: pluginapi.UIEventClick}, session)
				} else {
					shouldRender = false
				}
			case "c", "C":
				if u.activeTab == "edit" {
					u.editCompare = !u.editCompare
				} else if u.compareMode == "single" {
					u.compareMode = "split"
				} else {
					u.compareMode = "single"
				}
				u.recalcPreviewDisplayBoundsLocked()
			case "ArrowLeft", "Alt+ArrowLeft":
				if u.stepSelectedLocked(-1) {
					u.scheduleThumbsLocked(session)
					previewDelay = 15 * time.Millisecond
				}
			case "ArrowRight", "Alt+ArrowRight":
				if u.stepSelectedLocked(1) {
					u.scheduleThumbsLocked(session)
					previewDelay = 15 * time.Millisecond
				}
			case "=", "+", "Cmd+=", "Ctrl+=":
				u.setPreviewZoomLocked(u.previewZoom * 1.2)
			case "-", "Cmd+-", "Ctrl+-":
				u.setPreviewZoomLocked(u.previewZoom / 1.2)
			case "0", "Cmd+0", "Ctrl+0":
				u.setPreviewZoomLocked(1.0)
			case "f", "F":
				if len(u.items) > 0 {
					if u.fullscreenOpen {
						u.fullscreenOpen = false
					} else {
						u.openFullscreenLocked("both")
					}
				}
			case "Escape":
				switch {
				case u.localWarnOpen:
					u.localWarnOpen = false
					u.localWarnPendingAction = ""
				case u.profilesModalOpen:
					u.profilesModalOpen = false
					u.profileFormErr = ""
				case u.fullscreenOpen:
					u.fullscreenOpen = false
				case u.editEyedropper || u.bgKeyEyedropper:
					u.editEyedropper = false
					u.bgKeyEyedropper = false
				case u.editClonePicking:
					u.editClonePicking = false
				case len(u.pendingMaskStrokes) > 0:
					u.pendingMaskStrokes = nil
	u.pendingPromptMaskStrokes = nil
	u.promptErr = ""
				default:
					u.statusMsg = ""
					u.errorMsg = ""
				}
			default:
				shouldRender = false
			}
		} else {
			shouldRender = false
		}


	case "main.split":
		if event.Kind == pluginapi.UIEventResize {
			if w, err := strconv.Atoi(strings.TrimSpace(event.Value)); err == nil && w >= 280 && w <= 480 {
				u.railWidth = float32(w)
				if !u.viewportFromScroll && u.viewportW > 0 {
					u.stageW = max(360, u.viewportW-float64(w)-48)
					u.recalcPreviewDisplayBoundsLocked()
					shouldRender = true
					break
				}
			}
		}
		shouldRender = false

	case "btn.rail_toggle", "btn.rail_expand":
		u.railCollapsed = !u.railCollapsed
		if !u.viewportFromScroll && u.viewportW > 0 {
			railW := float64(u.railWidth)
			if u.railCollapsed {
				railW = 48
			}
			u.stageW = max(360, u.viewportW-railW-48)
			u.recalcPreviewDisplayBoundsLocked()
		}

	case "btn.local_reqs_toggle":
		u.localReqsExpanded = !u.localReqsExpanded

	case "tab.mode":
		switch event.Value {
		case "compress", "resize_crop", "strip_exif", "remove_bg", "edit":
			u.activeTab = event.Value
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}

	case "btn.cancel_download":
		if u.downloadCancel != nil {
			u.downloadCancel()
		}
		if u.inpaintDownloadCancel != nil {
			u.inpaintDownloadCancel()
		}

	default:
		out := u.dispatchFeatureEventLocked(event, session)
		if out.alreadyHandled {
			return nil
		}
		if out.handled {
			shouldRender = out.shouldRender
			previewDelay = out.previewDelay
			if out.scheduleThumbs {
				u.scheduleThumbsLocked(session)
			}
			toRemoveAssets = append(toRemoveAssets, out.removeAssets...)
		} else if handled, editRender, editPreviewDelay := u.handleEditEventLocked(event, session); handled {
			shouldRender = editRender
			previewDelay = editPreviewDelay
		} else {
			shouldRender = false
		}
	}

	if previewDelay >= 0 && len(u.items) > 0 {
		u.schedulePreviewLocked(previewDelay, session)
	}
	u.mu.Unlock()

	removeAssetFiles(assetsDir, toRemoveAssets)

	if !shouldRender {
		return nil
	}
	return u.renderSession(session)
}

func (u *LiveUI) dispatchFeatureEventLocked(event pluginapi.UIEvent, session *pluginapi.UISession) eventOutcome {
	if out := u.handlePreviewEventLocked(event, session); out.handled {
		return out
	}
	if out := u.handleQueueEventLocked(event, session); out.handled {
		return out
	}
	if out := u.handleCompressEventLocked(event); out.handled {
		return out
	}
	if out := u.handleResizeCropEventLocked(event); out.handled {
		return out
	}
	if out := u.handleStripExifEventLocked(event); out.handled {
		return out
	}
	if out := u.handleRemoveBGEventLocked(event, session); out.handled {
		return out
	}
	if out := u.handleBatchEventLocked(event, session); out.handled {
		return out
	}
	return eventOutcome{}
}

func (u *LiveUI) renderSession(session *pluginapi.UISession) error {
	u.renderMu.Lock()
	defer u.renderMu.Unlock()
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return nil
	}
	u.rev++
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if session != nil {
		if err := session.Render(tree); err != nil {
			session.Logger().Error("live ui render failed", "component", "liveui", "rev", tree.Rev, "error", pluginapi.RedactString(err.Error()))
			return err
		}
	}
	return nil
}

func (u *LiveUI) renderThrottled(session *pluginapi.UISession, force bool) {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return
	}
	now := time.Now()
	if !force && !u.lastProgressRender.IsZero() && now.Sub(u.lastProgressRender) < progressRenderInterval {
		u.mu.Unlock()
		return
	}
	u.lastProgressRender = now
	u.mu.Unlock()
	_ = u.renderSession(session)
}
