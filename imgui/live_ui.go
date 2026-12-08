package imgui

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
	"github.com/seiortech/mtools-sdk/settings"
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
	dataDir      string
	history      imgproc.HistoryRepository
	historyOpen  bool
	historyItems []job.HistoryEntry

	sessionCtx      context.Context
	sessionCancel   context.CancelFunc
	closed          bool
	wg              sync.WaitGroup
	lastSession     *pluginapi.UISession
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
	detectingSDCLI           bool
	detectModalOpen          bool
	detectCandidates         []bindiscover.Candidate
	detectSelectedIdx        int
	discoverer               bindiscover.Discoverer
	detectTimeout            time.Duration
	detectCancel             context.CancelFunc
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
		catalog:         cat,
		lang:            i18n.LangEN,
		dataDir:         dataDir,
		history:         imgproc.NewHistoryStore(dataDir),
		sessionCtx:      sCtx,
		sessionCancel:   sCancel,
		themeMode:       "light",
		activeTab:       "compress",
		railWidth:       defaultRailWidth,
		stageW:          defaultStageW,
		stageH:          defaultStageH,
		previewZoom:     1.0,
		fullscreenMode:  "both",
		fullscreenZoom:  1.0,
		previewLRU:      newPreviewLRU(maxPreviewCacheEntries, maxPreviewCacheBytes),
		beforeAssets:    newDiskAssetLRU(maxBeforeAssetsOnDisk),
		thumbAssets:     newDiskAssetLRU(maxThumbAssetsOnDisk),
		compressMode:    "convert",
		targetFormat:    imgproc.FormatWebP,
		quality:         82,
		maxSizePreset:   "none",
		autoDownscale:   true,
		skipIfLarger:    true,
		resizeMode:      imgproc.ResizeNone,
		resizeW:         "1920",
		resizeH:         "1080",
		resizePct:       "50",
		cropAspect:      "free",
		losslessStrip:   true,
		preserveICC:     true,
		autoOrient:      true,
		bgMode:          imgproc.BGRemoveCornerFlood,
		bgTolerance:     24,
		bgFeather:       2,
		bgFill:          "transparent",
		bgColorHex:      "#FFFFFF",
		bgGradHex2:      "#4A5D45",
		bgGradAngle:     45,
		bgKeyHex:        "#FFFFFF",
		compareMode:     "split",
		editCalloutNext: 1,
		itemOutcomes:    make(map[string]batchOutcome),
		suffix:          "_out",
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

// SetHistoryRepository overrides the history repository (intended for tests).
func (u *LiveUI) SetHistoryRepository(repo imgproc.HistoryRepository) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.history = repo
	if repo != nil {
		u.historyItems = repo.All()
	} else {
		u.historyItems = nil
	}
}

// SetDiscoverer overrides sd-cli binary discovery (intended for tests).
func (u *LiveUI) SetDiscoverer(d bindiscover.Discoverer) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.discoverer = d
}

// SetDetectTimeout overrides sd-cli detection timeout (intended for tests).
func (u *LiveUI) SetDetectTimeout(d time.Duration) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.detectTimeout = d
}

func (u *LiveUI) persistPluginSettingLocked(key, val string, session *pluginapi.UISession) {
	if u.dataDir == "" || key == "" {
		return
	}
	if err := os.MkdirAll(u.dataDir, 0o700); err != nil {
		if session != nil {
			session.Logger().Warn("failed to create plugin data dir for settings", "component", "liveui", "err", pluginapi.RedactString(err.Error()))
		}
		return
	}
	settingsPath := filepath.Join(u.dataDir, "settings.json")
	store, err := settings.NewJSONSettingsStore(settingsPath, nil)
	if err != nil {
		if session != nil {
			session.Logger().Warn("failed to open settings store", "component", "liveui", "err", pluginapi.RedactString(err.Error()))
		}
		return
	}
	store.Set(key, val)
	if err := store.Save(); err != nil {
		if session != nil {
			session.Logger().Warn("failed to save settings.json", "component", "liveui", "key", key, "err", pluginapi.RedactString(err.Error()))
		}
		u.errorMsg = u.t("detect.save_warning")
	}
}

func (u *LiveUI) startSDCLIDetectLocked(session *pluginapi.UISession) {
	if u.closed || u.detectingSDCLI {
		return
	}
	if u.detectCancel != nil {
		u.detectCancel()
	}
	timeout := u.detectTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	baseCtx := u.sessionCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	dctx, cancel := context.WithTimeout(baseCtx, timeout)
	u.detectCancel = cancel
	u.detectingSDCLI = true
	u.errorMsg = ""
	u.statusMsg = ""

	sharedDir := u.sharedToolsDir
	dataDir := u.dataDir
	customPath := u.customSDCLIPath
	disc := u.discoverer

	u.wg.Add(1)
	go func() {
		defer u.wg.Done()
		defer cancel()

		cands := imgproc.DiscoverSDCLIWith(dctx, disc, sharedDir, dataDir, customPath, true)

		u.mu.Lock()
		if u.closed {
			u.mu.Unlock()
			return
		}
		u.detectingSDCLI = false
		switch len(cands) {
		case 0:
			if errors.Is(dctx.Err(), context.DeadlineExceeded) {
				u.errorMsg = u.t("detect.timed_out")
			} else {
				u.errorMsg = u.t("detect.none_found")
			}
			u.detectModalOpen = false
			u.detectCandidates = nil
			u.detectSelectedIdx = 0
		case 1:
			u.applyDetectedSDCLILocked(cands[0], session)
		default:
			u.detectCandidates = cands
			u.detectSelectedIdx = 0
			u.detectModalOpen = true
		}
		u.rev++
		tree := u.buildTreeLocked()
		u.mu.Unlock()
		if session != nil {
			session.Logger().Info("sd-cli auto-detect complete", "component", "liveui", "candidates", len(cands))
			_ = session.Render(tree)
		}
	}()
}

func (u *LiveUI) applyDetectedSDCLILocked(cand bindiscover.Candidate, session *pluginapi.UISession) {
	chosen := filepath.Clean(strings.TrimSpace(cand.Path))
	if chosen == "" {
		return
	}
	u.customSDCLIPath = chosen
	if u.lastSettings == nil {
		u.lastSettings = make(map[string]string)
	}
	u.lastSettings["sd_cli_path"] = chosen
	u.persistPluginSettingLocked("sd_cli_path", chosen, session)
	u.refreshLocalPromptStatusLocked()
	if u.errorMsg == "" {
		ver := cand.Version
		if ver != "" {
			u.statusMsg = fmt.Sprintf("Selected sd-cli %s (%s)", ver, cand.Source.Label())
		} else {
			u.statusMsg = fmt.Sprintf("Selected sd-cli (%s)", cand.Source.Label())
		}
	}
}

func resolveHistoryEntryID(entries []job.HistoryEntry, targetSafeID string) string {
	used := make(map[string]int, len(entries))
	for i, e := range entries {
		if i >= 50 {
			break
		}
		var b strings.Builder
		for _, r := range strings.ToLower(strings.TrimSpace(e.ID)) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
			if b.Len() >= 32 {
				break
			}
		}
		base := b.String()
		if base == "" {
			base = fmt.Sprintf("item_%d", i+1)
		}
		used[base]++
		safeID := base
		if used[base] > 1 {
			safeID = fmt.Sprintf("%s_%d", base, used[base])
			if len(safeID) > 32 {
				safeID = safeID[:32]
			}
		}
		if safeID == targetSafeID {
			return e.ID
		}
	}
	return ""
}

// Open initializes state from launch params and settings and returns the initial UITree.
