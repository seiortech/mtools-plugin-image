package imgui

import (
	"bytes"
	"container/list"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disintegration/imaging"
	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/job"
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

type previewLRUEntry struct {
	path  string
	img   image.Image
	bytes int64
}

type previewLRU struct {
	maxEntries int
	maxBytes   int64
	curBytes   int64
	items      map[string]*list.Element
	order      *list.List
}

func newPreviewLRU(maxEntries int, maxBytes int64) *previewLRU {
	return &previewLRU{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		items:      make(map[string]*list.Element, maxEntries),
		order:      list.New(),
	}
}

func estimateImageBytes(img image.Image) int64 {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	sz := int64(max(b.Dx(), 1)) * int64(max(b.Dy(), 1)) * 4
	return sz
}

func (c *previewLRU) Get(path string) (image.Image, bool) {
	if c == nil {
		return nil, false
	}
	if el, ok := c.items[path]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*previewLRUEntry).img, true
	}
	return nil, false
}

func (c *previewLRU) Put(path string, img image.Image) {
	if c == nil || img == nil {
		return
	}
	sz := estimateImageBytes(img)
	if el, ok := c.items[path]; ok {
		c.order.MoveToFront(el)
		ent := el.Value.(*previewLRUEntry)
		c.curBytes -= ent.bytes
		ent.img = img
		ent.bytes = sz
		c.curBytes += sz
		c.evict(el)
		return
	}
	el := c.order.PushFront(&previewLRUEntry{
		path:  path,
		img:   img,
		bytes: sz,
	})
	c.items[path] = el
	c.curBytes += sz
	c.evict(el)
}

func (c *previewLRU) Delete(path string) {
	if c == nil {
		return
	}
	if el, ok := c.items[path]; ok {
		ent := el.Value.(*previewLRUEntry)
		c.curBytes -= ent.bytes
		if c.curBytes < 0 {
			c.curBytes = 0
		}
		delete(c.items, path)
		c.order.Remove(el)
	}
}

func (c *previewLRU) Clear() {
	if c == nil {
		return
	}
	clear(c.items)
	c.order.Init()
	c.curBytes = 0
}

func (c *previewLRU) evict(keep *list.Element) {
	for c.order.Len() > 1 && (c.order.Len() > c.maxEntries || c.curBytes > c.maxBytes) {
		back := c.order.Back()
		if back == nil || back == keep {
			break
		}
		ent := back.Value.(*previewLRUEntry)
		c.order.Remove(back)
		delete(c.items, ent.path)
		c.curBytes -= ent.bytes
		if c.curBytes < 0 {
			c.curBytes = 0
		}
	}
}

type diskAssetEntry struct {
	key  string
	file string
}

type diskAssetLRU struct {
	maxEntries int
	items      map[string]*list.Element
	order      *list.List
}

func newDiskAssetLRU(maxEntries int) *diskAssetLRU {
	return &diskAssetLRU{
		maxEntries: maxEntries,
		items:      make(map[string]*list.Element, maxEntries),
		order:      list.New(),
	}
}

func (d *diskAssetLRU) Get(key string) (string, bool) {
	if d == nil {
		return "", false
	}
	if el, ok := d.items[key]; ok {
		d.order.MoveToFront(el)
		return el.Value.(*diskAssetEntry).file, true
	}
	return "", false
}

func (d *diskAssetLRU) Put(key, file string) (evicted []string) {
	if d == nil || file == "" {
		return nil
	}
	if el, ok := d.items[key]; ok {
		d.order.MoveToFront(el)
		ent := el.Value.(*diskAssetEntry)
		if ent.file != "" && ent.file != file {
			evicted = append(evicted, ent.file)
		}
		ent.file = file
		return evicted
	}
	el := d.order.PushFront(&diskAssetEntry{key: key, file: file})
	d.items[key] = el
	for d.order.Len() > d.maxEntries {
		back := d.order.Back()
		if back == nil || back == el {
			break
		}
		ent := back.Value.(*diskAssetEntry)
		d.order.Remove(back)
		delete(d.items, ent.key)
		if ent.file != "" && ent.file != file {
			evicted = append(evicted, ent.file)
		}
	}
	return evicted
}

func (d *diskAssetLRU) Delete(key string) string {
	if d == nil {
		return ""
	}
	if el, ok := d.items[key]; ok {
		ent := el.Value.(*diskAssetEntry)
		d.order.Remove(el)
		delete(d.items, key)
		return ent.file
	}
	return ""
}

func (d *diskAssetLRU) DrainAll() []string {
	if d == nil {
		return nil
	}
	files := make([]string, 0, len(d.items))
	for _, el := range d.items {
		if f := el.Value.(*diskAssetEntry).file; f != "" {
			files = append(files, f)
		}
	}
	clear(d.items)
	d.order.Init()
	return files
}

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

type batchOutcome struct {
	Status     string // "done", "skipped", "failed"
	OutputPath string
	SavedBytes int64
	ErrText    string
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

func caseFoldPath(p string) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(clean)
	}
	return clean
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

func (u *LiveUI) refreshAIStatusLocked() {
	mPath, rtPath := imgproc.ResolveAIModelComponentsIn(u.sharedToolsDir, u.dataDir, u.customModelPath, u.customRTPath)
	u.aiModelFound = mPath != ""
	u.aiRuntimeFound = rtPath != ""
	u.aiModelReady = u.aiModelFound && u.aiRuntimeFound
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
		u.outDir = imgproc.ExpandHomePath(v)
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
	if u.dataDir != "" {
		if raw, err := os.ReadFile(filepath.Join(u.dataDir, "settings.json")); err == nil {
			parseJSONSettingsInto(raw, merged)
		} else if !os.IsNotExist(err) && session != nil {
			session.Logger().Warn("failed reading plugin settings", "component", "liveui", "error", pluginapi.RedactString(err.Error()))
		}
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

	case "btn.fullscreen_both":
		u.openFullscreenLocked("both")
	case "btn.fullscreen_after":
		u.openFullscreenLocked("after")
	case "btn.fullscreen_before":
		u.openFullscreenLocked("before")
	case "preview.after.canvas":
		if event.Kind == pluginapi.UIEventClick {
			u.openFullscreenLocked("after")
		} else {
			shouldRender = false
		}
	case "preview.before.canvas":
		if u.bgKeyEyedropper && u.activeTab == "remove_bg" && event.Kind == pluginapi.UIEventClick {
			pts := parseCanvasPoints(event.Value, max(u.beforeW, 1), max(u.beforeH, 1))
			if len(pts) > 0 {
				if hex, ok2 := u.sampleOriginalColorAtLocked(pts[0].X, pts[0].Y); ok2 {
					u.bgKeyHex = hex
					u.bgColorErr = ""
					u.bgKeyEyedropper = false
					previewDelay = 15 * time.Millisecond
					break
				}
			}
			u.bgKeyEyedropper = false
		} else if event.Kind == pluginapi.UIEventClick && u.activeTab != "resize_crop" {
			u.openFullscreenLocked("before")
		} else {
			shouldRender = false
		}
	case "fullscreen.dialog":
		if event.Kind == pluginapi.UIEventClose {
			u.fullscreenOpen = false
		} else {
			shouldRender = false
		}
	case "fullscreen.controls":
		if event.Kind == pluginapi.UIEventShortcut {
			switch event.Value {
			case "ArrowLeft":
				if u.stepSelectedLocked(-1) {
					u.scheduleThumbsLocked(session)
					previewDelay = 15 * time.Millisecond
				}
			case "ArrowRight":
				if u.stepSelectedLocked(1) {
					u.scheduleThumbsLocked(session)
					previewDelay = 15 * time.Millisecond
				}
			case "=", "+":
				u.setFullscreenZoomLocked(u.fullscreenZoom * 1.2)
			case "-":
				u.setFullscreenZoomLocked(u.fullscreenZoom / 1.2)
			case "0":
				u.setFullscreenZoomLocked(1.0)
			case "1":
				u.setFullscreenModeLocked("both")
			case "2":
				u.setFullscreenModeLocked("after")
			case "3":
				u.setFullscreenModeLocked("before")
			case "f", "F", "Escape":
				u.fullscreenOpen = false
			default:
				shouldRender = false
			}
		} else {
			shouldRender = false
		}
	case "btn.fs_mode_both":
		u.setFullscreenModeLocked("both")
	case "btn.fs_mode_after":
		u.setFullscreenModeLocked("after")
	case "btn.fs_mode_before":
		u.setFullscreenModeLocked("before")
	case "btn.fs_prev_image":
		if u.stepSelectedLocked(-1) {
			u.scheduleThumbsLocked(session)
			previewDelay = 15 * time.Millisecond
		}
	case "btn.fs_next_image":
		if u.stepSelectedLocked(1) {
			u.scheduleThumbsLocked(session)
			previewDelay = 15 * time.Millisecond
		}
	case "btn.fs_zoom_in":
		u.setFullscreenZoomLocked(u.fullscreenZoom * 1.2)
	case "btn.fs_zoom_out":
		u.setFullscreenZoomLocked(u.fullscreenZoom / 1.2)
	case "btn.fs_zoom_fit":
		u.setFullscreenZoomLocked(1.0)
	case "fullscreen.scroll":
		switch event.Kind {
		case pluginapi.UIEventScroll:
			shouldRender = u.handleFullscreenScrollLocked(event.Value)
		case pluginapi.UIEventZoom:
			if factor, err := strconv.ParseFloat(strings.TrimSpace(event.Value), 64); err == nil && factor > 0 {
				u.setFullscreenZoomLocked(u.fullscreenZoom * factor)
			} else {
				shouldRender = false
			}
		default:
			shouldRender = false
		}

	case "stage.scroll":
		switch event.Kind {
		case pluginapi.UIEventScroll:
			shouldRender = u.handleStageScrollLocked(event.Value)
		case pluginapi.UIEventZoom:
			if factor, err := strconv.ParseFloat(strings.TrimSpace(event.Value), 64); err == nil && factor > 0 {
				u.setPreviewZoomLocked(u.previewZoom * factor)
			} else {
				shouldRender = false
			}
		default:
			shouldRender = false
		}

	case "btn.zoom_in":
		u.setPreviewZoomLocked(u.previewZoom * 1.2)
	case "btn.zoom_out":
		u.setPreviewZoomLocked(u.previewZoom / 1.2)
	case "btn.zoom_fit":
		u.setPreviewZoomLocked(1.0)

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

	case "btn.queue_toggle":
		u.queueExpanded = !u.queueExpanded

	case "btn.compress_adv_toggle":
		u.compressShowAdvanced = !u.compressShowAdvanced

	case "btn.bg_adv_toggle":
		u.bgShowAdvanced = !u.bgShowAdvanced

	case "btn.strip_adv_toggle":
		u.stripShowAdvanced = !u.stripShowAdvanced

	case "btn.local_reqs_toggle":
		u.localReqsExpanded = !u.localReqsExpanded

	case "tab.mode":
		switch event.Value {
		case "compress", "resize_crop", "strip_exif", "remove_bg", "edit":
			u.activeTab = event.Value
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}

	case "btn.add_images", "btn.queue_add", "empty.state":
		if u.running {
			shouldRender = false
			break
		}
		paths := splitPickerPaths(event.Value)
		if len(paths) > 0 {
			if len(paths) <= 8 {
				u.addPathsLocked(paths)
				u.syncSelectedPreviewFromCacheLocked()
				u.scheduleThumbsLocked(session)
				previewDelay = 0
			} else {
				u.startProbeWorkerLocked(paths, session)
			}
		}

	case "btn.prev_image", "nav.prev_image":
		if u.stepSelectedLocked(-1) {
			u.scheduleThumbsLocked(session)
			previewDelay = 15 * time.Millisecond
		}

	case "btn.next_image", "nav.next_image":
		if u.stepSelectedLocked(1) {
			u.scheduleThumbsLocked(session)
			previewDelay = 15 * time.Millisecond
		}

	case "btn.queue_prev_page":
		if u.queuePage > 0 {
			u.queuePage--
			u.scheduleThumbsLocked(session)
		} else {
			shouldRender = false
		}

	case "btn.queue_next_page":
		maxPage := max(0, (len(u.items)-1)/queuePageSize)
		if u.queuePage < maxPage {
			u.queuePage++
			u.scheduleThumbsLocked(session)
		} else {
			shouldRender = false
		}

	case "btn.clear_all":
		if u.running {
			shouldRender = false
			break
		}
		if u.probeCancel != nil {
			u.probeCancel()
			u.probeCancel = nil
		}
		u.items = nil
		u.selectedIdx = 0
		u.queuePage = 0
		u.fullscreenOpen = false
		u.beforePreview = ""
		u.afterPreview = ""
		u.afterSummary = ""
		u.statusMsg = ""
		u.lastOutPath = ""
		u.afterImgW = 0
		u.afterImgH = 0
		clear(u.itemOutcomes)
		u.resetTransientEditStateLocked()
		u.cancelPreviewLocked()
		u.previewLRU.Clear()
		toRemoveAssets = append(toRemoveAssets, u.beforeAssets.DrainAll()...)
		toRemoveAssets = append(toRemoveAssets, u.thumbAssets.DrainAll()...)
		if u.afterSlotFile != "" {
			toRemoveAssets = append(toRemoveAssets, u.afterSlotFile)
			u.afterSlotFile = ""
		}

	case "btn.remove_item":
		if u.running {
			shouldRender = false
			break
		}
		var rm bool
		rm, toRemoveAssets = u.removeItemAtLocked(u.selectedIdx)
		if rm {
			u.scheduleThumbsLocked(session)
			previewDelay = 15 * time.Millisecond
		}

	case "btn.add_folder":
		if u.running {
			shouldRender = false
			break
		}
		dir := strings.TrimSpace(event.Value)
		if dir != "" {
			entries, rerr := os.ReadDir(dir)
			if rerr == nil {
				var paths []string
				for _, e := range entries {
					if !e.IsDir() && imgproc.IsSupportedExt(e.Name()) {
						paths = append(paths, filepath.Join(dir, e.Name()))
					}
				}
				if len(paths) > 0 {
					if len(paths) <= 8 {
						addedFirst := len(u.items) == 0
						u.addPathsLocked(paths)
						u.syncSelectedPreviewFromCacheLocked()
						if len(u.items) > 0 {
							u.scheduleThumbsLocked(session)
							if addedFirst {
								previewDelay = 0
							} else {
								previewDelay = 15 * time.Millisecond
							}
						}
					} else {
						u.startProbeWorkerLocked(paths, session)
					}
				}
			}
		}

	case "btn.compare_toggle":
		if u.compareMode == "single" {
			u.compareMode = "split"
		} else {
			u.compareMode = "single"
		}
		u.recalcPreviewDisplayBoundsLocked()

	case "btn.peek_original":
		u.peekOriginal = !u.peekOriginal

	case "chk.apply_edits":
		u.applyEditsToExport = !u.applyEditsToExport

	case "queue.list":
		changed := false
		if idx, err := strconv.Atoi(event.Value); err == nil && idx >= 0 && idx < len(u.items) {
			if u.selectedIdx != idx {
				u.selectedIdx = idx
				changed = true
			}
		} else {
			for i, it := range u.items {
				if it.Path == event.Value || it.Name == event.Value || fmt.Sprintf("queue.item.%d", i) == event.Value {
					if u.selectedIdx != i {
						u.selectedIdx = i
						changed = true
					}
					break
				}
			}
		}
		if changed {
			u.queuePage = u.selectedIdx / queuePageSize
			u.resetTransientEditStateLocked()
			u.syncSelectedPreviewFromCacheLocked()
			u.scheduleThumbsLocked(session)
			previewDelay = 15 * time.Millisecond
		}

	// Compress & Convert
	case "compress.mode":
		switch event.Value {
		case "compress_only":
			u.compressMode = "compress_only"
			u.targetFormat = imgproc.FormatOriginal
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		case "convert":
			u.compressMode = "convert"
			if u.targetFormat == imgproc.FormatOriginal {
				u.targetFormat = imgproc.FormatWebP
			}
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}

	case "compress.format":
		switch event.Value {
		case "original":
			u.compressMode = "compress_only"
			u.targetFormat = imgproc.FormatOriginal
		case "webp":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatWebP
		case "avif":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatAVIF
		case "png":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatPNG
		case "jpg":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatJPG
		case "svg":
			u.compressMode = "convert"
			u.targetFormat = imgproc.FormatSVG
		}
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond

	case "fmt.original":
		u.compressMode = "compress_only"
		u.targetFormat = imgproc.FormatOriginal
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "fmt.webp":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatWebP
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "fmt.avif":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatAVIF
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "fmt.png":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatPNG
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "fmt.jpg":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatJPG
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "fmt.svg":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatSVG
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond

	case "slider.quality":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			q := clampInt(int(math.Round(v)), 10, 100)
			if q != u.quality {
				u.quality = q
				u.qualityDirty = true
				u.syncSelectedPreviewFromCacheLocked()
				previewDelay = 120 * time.Millisecond
				if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
					if u.resolvedTargetFormatLocked(u.items[u.selectedIdx]) == imgproc.FormatAVIF {
						previewDelay = 250 * time.Millisecond
					}
				}
			} else {
				shouldRender = false
			}
		}

	case "compress.maxsize":
		switch event.Value {
		case "none", "500kb", "1mb", "2mb", "5mb":
			u.maxSizePreset = event.Value
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}
	case "maxsize.none":
		u.maxSizePreset = "none"
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "maxsize.500kb":
		u.maxSizePreset = "500kb"
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "maxsize.1mb":
		u.maxSizePreset = "1mb"
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "maxsize.2mb":
		u.maxSizePreset = "2mb"
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "maxsize.5mb":
		u.maxSizePreset = "5mb"
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond

	case "chk.auto_downscale":
		u.autoDownscale = !u.autoDownscale
		if u.maxSizePreset != "none" {
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}
	case "chk.skip_larger":
		u.skipIfLarger = !u.skipIfLarger

	case "preset.web":
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatWebP
		u.quality = 80
		u.qualityDirty = true
		u.skipIfLarger = true
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "preset.social_jpg":
		u.activeTab = "resize_crop"
		u.resizeMode = imgproc.ResizeFit
		u.resizeW = "1080"
		u.resizeH = "1080"
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "preset.avatar_512":
		u.activeTab = "resize_crop"
		u.resizeMode = imgproc.ResizeFit
		u.resizeW = "512"
		u.resizeH = "512"
		u.cropAspect = "1:1"
		u.applyAspectToSelectedLocked(1, 1)
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "preset.avif_small":
		u.activeTab = "compress"
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatAVIF
		u.quality = 62
		u.qualityDirty = true
		u.skipIfLarger = true
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "preset.archival_png":
		u.activeTab = "compress"
		u.compressMode = "convert"
		u.targetFormat = imgproc.FormatPNG
		u.skipIfLarger = false
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "preset.privacy":
		u.activeTab = "strip_exif"
		u.losslessStrip = true
		u.preserveICC = true
		u.preserveDirty = true
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond

	// Resize & Crop
	case "resize.mode":
		switch event.Value {
		case "none":
			u.resizeMode = imgproc.ResizeNone
		case "fit":
			u.resizeMode = imgproc.ResizeFit
		case "exact":
			u.resizeMode = imgproc.ResizeExact
		case "percent":
			u.resizeMode = imgproc.ResizePercent
		}
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "rmode.none":
		u.resizeMode = imgproc.ResizeNone
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "rmode.fit":
		u.resizeMode = imgproc.ResizeFit
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "rmode.exact":
		u.resizeMode = imgproc.ResizeExact
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "rmode.percent":
		u.resizeMode = imgproc.ResizePercent
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "input.width":
		u.resizeW = strings.TrimSpace(event.Value)
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 120 * time.Millisecond
	case "input.height":
		u.resizeH = strings.TrimSpace(event.Value)
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 120 * time.Millisecond
	case "input.percent":
		u.resizePct = strings.TrimSpace(event.Value)
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 120 * time.Millisecond

	case "crop.aspect":
		switch event.Value {
		case "free":
			u.cropAspect = "free"
		case "1:1":
			u.cropAspect = "1:1"
			u.applyAspectToSelectedLocked(1, 1)
		case "4:3":
			u.cropAspect = "4:3"
			u.applyAspectToSelectedLocked(4, 3)
		case "16:9":
			u.cropAspect = "16:9"
			u.applyAspectToSelectedLocked(16, 9)
		case "3:2":
			u.cropAspect = "3:2"
			u.applyAspectToSelectedLocked(3, 2)
		}
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond

	case "aspect.free":
		u.cropAspect = "free"
	case "aspect.1_1":
		u.cropAspect = "1:1"
		u.applyAspectToSelectedLocked(1, 1)
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "aspect.4_3":
		u.cropAspect = "4:3"
		u.applyAspectToSelectedLocked(4, 3)
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "aspect.16_9":
		u.cropAspect = "16:9"
		u.applyAspectToSelectedLocked(16, 9)
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "aspect.3_2":
		u.cropAspect = "3:2"
		u.applyAspectToSelectedLocked(3, 2)
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond

	case "btn.rotate_cw":
		if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
			u.items[u.selectedIdx].RotateDeg = (u.items[u.selectedIdx].RotateDeg + 90) % 360
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}
	case "btn.flip_h":
		if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
			u.items[u.selectedIdx].FlipH = !u.items[u.selectedIdx].FlipH
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}
	case "btn.crop_reset":
		if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
			u.items[u.selectedIdx].Crop = imgproc.DefaultCropRect()
			u.items[u.selectedIdx].RotateDeg = 0
			u.items[u.selectedIdx].FlipH = false
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}
	case "btn.apply_aspect_all":
		if u.selectedIdx >= 0 && u.selectedIdx < len(u.items) {
			hasRatio, ratio := cropAspectRatio(u.cropAspect)
			if !hasRatio {
				c := u.items[u.selectedIdx].Crop
				for i := range u.items {
					u.items[i].Crop = c
				}
			} else {
				for i := range u.items {
					u.items[i].Crop = centeredAspectCrop(u.items[i], ratio, u.autoOrient)
				}
			}
			u.statusMsg = u.t("crop.applied_all")
		}

	case "crop.box":
		u.handleCropDragLocked(event)
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond

	// EXIF Stripper
	case "chk.lossless":
		u.losslessStrip = !u.losslessStrip
	case "chk.preserve_icc":
		u.preserveICC = !u.preserveICC
		u.preserveDirty = true
	case "chk.auto_orient":
		u.autoOrient = !u.autoOrient
		u.autoOrientDirty = true
		u.previewLRU.Clear()
		toRemoveAssets = append(toRemoveAssets, u.beforeAssets.DrainAll()...)
		toRemoveAssets = append(toRemoveAssets, u.thumbAssets.DrainAll()...)
		u.syncSelectedPreviewFromCacheLocked()
		u.scheduleThumbsLocked(session)
		previewDelay = 15 * time.Millisecond
	case "chk.overwrite":
		u.overwrite = !u.overwrite

	// Background Remover
	case "bg.mode":
		switch event.Value {
		case string(imgproc.BGRemoveCornerFlood):
			u.bgMode = imgproc.BGRemoveCornerFlood
		case string(imgproc.BGRemovePaperLuminance):
			u.bgMode = imgproc.BGRemovePaperLuminance
		case string(imgproc.BGRemoveColorKey):
			u.bgMode = imgproc.BGRemoveColorKey
		case string(imgproc.BGRemoveAISubject):
			u.bgMode = imgproc.BGRemoveAISubject
		}
		previewDelay = 15 * time.Millisecond
	case "bg.corner_flood":
		u.bgMode = imgproc.BGRemoveCornerFlood
		previewDelay = 15 * time.Millisecond
	case "bg.paper_luminance":
		u.bgMode = imgproc.BGRemovePaperLuminance
		previewDelay = 15 * time.Millisecond
	case "bg.color_key":
		u.bgMode = imgproc.BGRemoveColorKey
		previewDelay = 15 * time.Millisecond
	case "bg.ai_subject":
		u.bgMode = imgproc.BGRemoveAISubject
		previewDelay = 15 * time.Millisecond
	case "slider.tolerance":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			tVal := clampInt(int(math.Round(v)), 1, 100)
			if tVal != u.bgTolerance {
				u.bgTolerance = tVal
				previewDelay = 120 * time.Millisecond
			} else {
				shouldRender = false
			}
		}
	case "slider.feather":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			fVal := clampInt(int(math.Round(v)), 0, 30)
			if fVal != u.bgFeather {
				u.bgFeather = fVal
				previewDelay = 120 * time.Millisecond
			} else {
				shouldRender = false
			}
		}
	case "bg.fill":
		switch event.Value {
		case "transparent", "white", "sage", "solid", "gradient", "image":
			u.bgFill = event.Value
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}
	case "bg.color_hex":
		hex := strings.TrimSpace(event.Value)
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgColorHex = strings.ToUpper(hex)
			u.bgColorErr = ""
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		} else if hex == "" {
			u.bgColorHex = "#E4EBE2"
			u.bgColorErr = ""
		} else {
			u.bgColorErr = u.t("edit.invalid_hex")
		}
	case "bg.grad_hex2":
		hex := strings.TrimSpace(event.Value)
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgGradHex2 = strings.ToUpper(hex)
			u.bgColorErr = ""
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		} else if hex == "" {
			u.bgGradHex2 = "#6B8064"
			u.bgColorErr = ""
		} else {
			u.bgColorErr = u.t("edit.invalid_hex")
		}
	case "bg.key_hex":
		hex := strings.TrimSpace(event.Value)
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgKeyHex = strings.ToUpper(hex)
			u.bgColorErr = ""
			previewDelay = 15 * time.Millisecond
		} else if hex != "" {
			u.bgColorErr = u.t("edit.invalid_hex")
		}
	case "btn.bg_key_eyedropper":
		u.bgKeyEyedropper = !u.bgKeyEyedropper
	case "chk.bg_decontaminate":
		u.bgDecontaminate = !u.bgDecontaminate
		previewDelay = 15 * time.Millisecond
	case "slider.bg_edge_shift":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			sVal := clampInt(int(math.Round(v)), -4, 4)
			if sVal != u.bgEdgeShift {
				u.bgEdgeShift = sVal
				previewDelay = 120 * time.Millisecond
			} else {
				shouldRender = false
			}
		}
	case "btn.toggle_model_manager":
		u.showModelManager = !u.showModelManager
	case "bg.grad_angle":
		if v, err := strconv.Atoi(strings.TrimSpace(event.Value)); err == nil {
			u.bgGradAngle = ((v % 360) + 360) % 360
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}
	case "bg.image_pick":
		if p := strings.TrimSpace(event.Value); p != "" {
			u.bgImagePath = p
			u.bgFill = "image"
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}
	case "slider.bg_blur":
		if v, err := strconv.ParseFloat(event.Value, 64); err == nil {
			u.bgImageBlur = clampInt(int(math.Round(v)), 0, 40)
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}
	case "bgfill.transparent":
		u.bgFill = "transparent"
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "bgfill.white":
		u.bgFill = "white"
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "bgfill.sage":
		u.bgFill = "sage"
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond

	case "btn.ai_locate":
		if event.Value != "" {
			u.customModelPath = strings.TrimSpace(event.Value)
			u.refreshAIStatusLocked()
			previewDelay = 15 * time.Millisecond
		}

	case "btn.ai_locate_runtime":
		if event.Value != "" {
			u.customRTPath = strings.TrimSpace(event.Value)
			u.refreshAIStatusLocked()
			previewDelay = 15 * time.Millisecond
		}

	case "btn.ai_download":
		if !u.downloadingAI && !u.downloadingInpaint {
			dlCtx, dlCancel := context.WithCancel(u.sessionCtx)
			u.downloadingAI = true
			u.downloadCancel = dlCancel
			u.progressDone = 0
			u.progressTotal = 100
			u.progressMsg = u.t("bg.ai_downloading")
			u.mu.Unlock()
			_ = u.renderSession(session)
			u.wg.Add(1)
			go u.runDownloadAIModel(dlCtx, session)
			return nil
		}

	case "btn.cancel_download":
		if u.downloadCancel != nil {
			u.downloadCancel()
		}
		if u.inpaintDownloadCancel != nil {
			u.inpaintDownloadCancel()
		}

	case "input.outdir":
		u.outDir = imgproc.ExpandHomePath(strings.TrimSpace(event.Value))
		u.outDirDirty = true

	case "btn.cancel":
		if u.cancelJob != nil {
			u.cancelJob()
		}

	case "btn.run":
		if !u.running && len(u.items) > 0 {
			spec := u.buildBatchSpecLocked()
			jobCtx, cancel := context.WithCancel(u.sessionCtx)
			u.running = true
			u.cancelJob = cancel
			u.progressDone = 0
			u.progressTotal = len(spec.Items)
			u.progressMsg = u.t("action.running")
			u.lastProgressRender = time.Time{}
			u.statusMsg = ""
			u.errorMsg = ""
			if session != nil {
				session.Logger().Info("batch job started", "component", "liveui", "mode", spec.Mode, "files", len(spec.Items))
			}
			u.mu.Unlock()
			_ = u.renderSession(session)
			u.wg.Add(1)
			go u.runBatchJob(jobCtx, spec, session)
			return nil
		}

	default:
		if handled, editRender, editPreviewDelay := u.handleEditEventLocked(event, session); handled {
			shouldRender = editRender
			previewDelay = editPreviewDelay
		} else {
			var dynamicChanged bool
			var rmAssets []string
			shouldRender, dynamicChanged, rmAssets = u.handleDynamicQueueEventLocked(event)
			toRemoveAssets = append(toRemoveAssets, rmAssets...)
			if dynamicChanged {
				u.scheduleThumbsLocked(session)
				previewDelay = 15 * time.Millisecond
			}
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

func (u *LiveUI) handleStageScrollLocked(val string) bool {
	parts := strings.Split(val, ",")
	if len(parts) < 4 {
		return false
	}
	cw, errW := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	ch, errH := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
	if errW != nil || errH != nil || cw <= 0 || ch <= 0 {
		return false
	}
	if u.viewportFromScroll && math.Abs(cw-u.stageW) < 8 && math.Abs(ch-u.stageH) < 8 {
		return false
	}
	u.stageW = cw
	u.stageH = ch
	u.viewportFromScroll = true
	u.recalcPreviewDisplayBoundsLocked()
	return true
}

func (u *LiveUI) setPreviewZoomLocked(z float64) {
	u.previewZoom = clampFloat(z, minPreviewZoom, maxPreviewZoom)
	u.recalcPreviewDisplayBoundsLocked()
}

func (u *LiveUI) openFullscreenLocked(mode string) {
	if len(u.items) == 0 {
		return
	}
	switch mode {
	case "after", "before", "both":
		u.fullscreenMode = mode
	default:
		u.fullscreenMode = "both"
	}
	u.fullscreenOpen = true
	u.fullscreenZoom = 1.0
	u.recalcFullscreenDisplayBoundsLocked()
}

func (u *LiveUI) setFullscreenModeLocked(mode string) {
	switch mode {
	case "after", "before", "both":
		if u.fullscreenMode == mode {
			return
		}
		u.fullscreenMode = mode
		u.recalcFullscreenDisplayBoundsLocked()
	}
}

func (u *LiveUI) setFullscreenZoomLocked(z float64) {
	u.fullscreenZoom = clampFloat(z, minPreviewZoom, maxFullscreenZoom)
	u.recalcFullscreenDisplayBoundsLocked()
}

func (u *LiveUI) handleFullscreenScrollLocked(val string) bool {
	parts := strings.Split(val, ",")
	if len(parts) < 4 {
		return false
	}
	cw, errW := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	ch, errH := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
	if errW != nil || errH != nil || cw <= 0 || ch <= 0 {
		return false
	}
	if u.fsViewportFromScroll && math.Abs(cw-u.fsStageW) < 8 && math.Abs(ch-u.fsStageH) < 8 {
		return false
	}
	u.fsStageW = cw
	u.fsStageH = ch
	u.fsViewportFromScroll = true
	u.recalcFullscreenDisplayBoundsLocked()
	return true
}

func (u *LiveUI) handleDynamicQueueEventLocked(event pluginapi.UIEvent) (shouldRender bool, previewNeeded bool, rmAssets []string) {
	if strings.HasPrefix(event.Node, "bg.key_swatch.") {
		hex := "#" + strings.TrimPrefix(event.Node, "bg.key_swatch.")
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgKeyHex = strings.ToUpper(hex)
			u.bgColorErr = ""
			return true, true, nil
		}
		return false, false, nil
	}
	if strings.HasPrefix(event.Node, "bg.swatch.") {
		hex := "#" + strings.TrimPrefix(event.Node, "bg.swatch.")
		if _, err := imgproc.ParseHexColor(hex); err == nil {
			u.bgColorHex = strings.ToUpper(hex)
			u.bgColorErr = ""
			u.syncSelectedPreviewFromCacheLocked()
			return true, true, nil
		}
		return false, false, nil
	}
	if strings.HasPrefix(event.Node, "ai.model_del.") {
		idxStr := strings.TrimPrefix(event.Node, "ai.model_del.")
		if idx, err := strconv.Atoi(idxStr); err == nil {
			models := imgproc.ListInstalledAIModels(u.sharedToolsDir, u.dataDir, u.customModelPath, u.customInpaintModelPath, u.customRTPath)
			if idx >= 0 && idx < len(models) {
				if derr := imgproc.DeleteAIModelFile(models[idx].Path); derr == nil {
					if caseFoldPath(models[idx].Path) == caseFoldPath(u.customModelPath) {
						u.customModelPath = ""
					}
					if caseFoldPath(models[idx].Path) == caseFoldPath(u.customInpaintModelPath) {
						u.customInpaintModelPath = ""
					}
					if caseFoldPath(models[idx].Path) == caseFoldPath(u.customRTPath) {
						u.customRTPath = ""
					}
					u.refreshAIStatusLocked()
					u.refreshInpaintAIStatusLocked()
					u.statusMsg = u.t("bg.model_deleted", models[idx].Name)
					return true, true, nil
				}
			}
		}
		return false, false, nil
	}
	if strings.HasPrefix(event.Node, "queue.select.") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(event.Node, "queue.select.")); err == nil {
			if idx >= 0 && idx < len(u.items) {
				if u.selectedIdx == idx {
					return false, false, nil
				}
				u.selectedIdx = idx
				u.queuePage = idx / queuePageSize
				u.resetTransientEditStateLocked()
				u.syncSelectedPreviewFromCacheLocked()
				return true, true, nil
			}
		}
		return false, false, nil
	}
	if strings.HasPrefix(event.Node, "queue.rm.") {
		if u.running {
			return false, false, nil
		}
		if idx, err := strconv.Atoi(strings.TrimPrefix(event.Node, "queue.rm.")); err == nil {
			changed, evicted := u.removeItemAtLocked(idx)
			return true, changed, evicted
		}
		return false, false, nil
	}
	return false, false, nil
}

func (u *LiveUI) stepSelectedLocked(delta int) bool {
	if len(u.items) <= 1 {
		return false
	}
	next := u.selectedIdx + delta
	if next < 0 {
		next = 0
	} else if next >= len(u.items) {
		next = len(u.items) - 1
	}
	if next != u.selectedIdx {
		u.selectedIdx = next
		u.queuePage = next / queuePageSize
		u.resetTransientEditStateLocked()
		u.syncSelectedPreviewFromCacheLocked()
		return true
	}
	return false
}

func (u *LiveUI) removeItemAtLocked(idx int) (bool, []string) {
	if idx < 0 || idx >= len(u.items) {
		return false, nil
	}
	removed := u.items[idx]
	delete(u.itemOutcomes, removed.Path)
	u.previewLRU.Delete(removed.Path)
	var evicted []string
	if f := u.beforeAssets.Delete(removed.Path); f != "" {
		evicted = append(evicted, f)
	}
	if f := u.thumbAssets.Delete(removed.Path); f != "" {
		evicted = append(evicted, f)
	}
	wasSelected := idx == u.selectedIdx
	u.items = append(u.items[:idx], u.items[idx+1:]...)
	if len(u.items) == 0 {
		u.selectedIdx = 0
		u.queuePage = 0
		u.fullscreenOpen = false
		u.beforePreview = ""
		u.afterPreview = ""
		u.afterSummary = ""
		u.afterImgW = 0
		u.afterImgH = 0
		if u.afterSlotFile != "" {
			evicted = append(evicted, u.afterSlotFile)
			u.afterSlotFile = ""
		}
		u.resetTransientEditStateLocked()
		u.cancelPreviewLocked()
		return false, evicted
	}
	if idx < u.selectedIdx {
		u.selectedIdx--
	}
	if u.selectedIdx >= len(u.items) {
		u.selectedIdx = len(u.items) - 1
	}
	u.queuePage = u.selectedIdx / queuePageSize
	if wasSelected {
		u.resetTransientEditStateLocked()
	}
	u.syncSelectedPreviewFromCacheLocked()
	return true, evicted
}

func (u *LiveUI) addPathsLocked(paths []string) {
	prevCount := len(u.items)
	seen := make(map[string]struct{}, len(u.items))
	for _, it := range u.items {
		seen[caseFoldPath(it.Path)] = struct{}{}
	}
	for _, p := range paths {
		key := caseFoldPath(p)
		if _, exists := seen[key]; exists {
			continue
		}
		item, err := imgproc.ProbeFile(p)
		if err != nil {
			u.errorMsg = mapImgprocError(u, err)
			continue
		}
		seen[key] = struct{}{}
		u.items = append(u.items, item)
		if u.outDir == "" {
			u.outDir = filepath.Join(filepath.Dir(p), "mtools-image-out")
		}
	}
	if prevCount < 2 && len(u.items) >= 2 {
		u.queueExpanded = true
	}
	if u.selectedIdx >= len(u.items) {
		u.selectedIdx = max(0, len(u.items)-1)
	}
}

func (u *LiveUI) startProbeWorkerLocked(paths []string, session *pluginapi.UISession) {
	if u.probeCancel != nil {
		u.probeCancel()
	}
	u.probeGen++
	gen := u.probeGen
	pCtx, pCancel := context.WithCancel(u.sessionCtx)
	u.probeCancel = pCancel
	u.probing = true
	u.progressDone = 0
	u.progressTotal = len(paths)
	u.progressMsg = u.t("queue.scanning", len(paths))
	u.lastProgressRender = time.Time{}

	existing := make(map[string]struct{}, len(u.items))
	for _, it := range u.items {
		existing[caseFoldPath(it.Path)] = struct{}{}
	}

	u.wg.Add(1)
	go u.runProbeWorker(pCtx, gen, paths, existing, session)
}

func (u *LiveUI) runProbeWorker(ctx context.Context, gen uint64, paths []string, existing map[string]struct{}, session *pluginapi.UISession) {
	defer u.wg.Done()

	var unique []string
	for _, p := range paths {
		key := caseFoldPath(p)
		if _, ok := existing[key]; !ok {
			existing[key] = struct{}{}
			unique = append(unique, p)
		}
	}

	if len(unique) > 0 {
		results := make([]*imgproc.ImageItem, len(unique))
		errs := make([]error, len(unique))
		workers := min(4, len(unique))
		jobs := make(chan int, len(unique))
		for i := range unique {
			jobs <- i
		}
		close(jobs)

		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					if ctx.Err() != nil {
						return
					}
					item, err := imgproc.ProbeFile(unique[idx])
					if err != nil {
						errs[idx] = err
					} else {
						results[idx] = &item
					}
				}
			}()
		}
		wg.Wait()

		if ctx.Err() == nil {
			u.mu.Lock()
			if !u.closed && u.probeGen == gen {
				curSet := make(map[string]struct{}, len(u.items))
				for _, cur := range u.items {
					curSet[caseFoldPath(cur.Path)] = struct{}{}
				}
				var lastErr string
				failCount := 0
				addedFirst := len(u.items) == 0
				for i, it := range results {
					if errs[i] != nil {
						failCount++
						lastErr = mapImgprocError(u, errs[i])
						continue
					}
					if it == nil {
						continue
					}
					key := caseFoldPath(it.Path)
					if _, dup := curSet[key]; dup {
						continue
					}
					curSet[key] = struct{}{}
					u.items = append(u.items, *it)
					if u.outDir == "" {
						u.outDir = filepath.Join(filepath.Dir(it.Path), "mtools-image-out")
					}
				}
				if failCount > 0 && session != nil {
					session.Logger().Warn("batch probe had failures", "component", "liveui", "failed", failCount)
				}
				if lastErr != "" {
					u.errorMsg = lastErr
				}
				if u.selectedIdx >= len(u.items) {
					u.selectedIdx = max(0, len(u.items)-1)
				}
				u.probing = false
				if !u.running && !u.downloadingAI && !u.downloadingInpaint {
					u.progressMsg = ""
				}
				u.syncSelectedPreviewFromCacheLocked()
				if len(u.items) > 0 {
					u.scheduleThumbsLocked(session)
					if addedFirst {
						u.schedulePreviewLocked(0, session)
					} else {
						u.schedulePreviewLocked(15*time.Millisecond, session)
					}
				}
			}
			u.mu.Unlock()
			u.renderThrottled(session, true)
			return
		}
	}

	u.mu.Lock()
	if u.probeGen == gen {
		u.probing = false
		if !u.running && !u.downloadingAI && !u.downloadingInpaint {
			u.progressMsg = ""
		}
	}
	u.mu.Unlock()
	u.renderThrottled(session, true)
}

func (u *LiveUI) cancelPreviewLocked() {
	u.previewGen++
	if u.previewTimer != nil {
		u.previewTimer.Stop()
		u.previewTimer = nil
	}
	if u.previewCancel != nil {
		u.previewCancel()
		u.previewCancel = nil
	}
}

func (u *LiveUI) previewCardBoxLocked() (float64, float64) {
	sw := u.stageW
	if sw <= 0 {
		sw = defaultStageW
	}
	sh := u.stageH
	if sh <= 0 {
		sh = defaultStageH
	}
	z := u.previewZoom
	if z <= 0 {
		z = 1.0
	}
	baseW := max(220.0, (sw-32-16-56)/2.0)
	if u.activeTab == "edit" && !u.editCompare {
		baseW = max(320.0, sw-32-16-40)
	}
	baseH := max(220.0, sh-32-28-26-12-46)
	return clampFloat(baseW*z, 180, 1400), clampFloat(baseH*z, 180, 1400)
}

func orientedDimensions(item imgproc.ImageItem, autoOrient bool) (float64, float64) {
	w := float64(max(item.Width, 1))
	h := float64(max(item.Height, 1))
	if autoOrient && item.Meta.Orientation >= 5 && item.Meta.Orientation <= 8 {
		return h, w
	}
	return w, h
}

func (u *LiveUI) recalcPreviewDisplayBoundsLocked() {
	cardMaxW, cardMaxH := u.previewCardBoxLocked()
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		u.beforeW = min(cardMaxW, 360)
		u.beforeH = min(cardMaxH, 360)
		u.afterW = u.beforeW
		u.afterH = u.beforeH
		return
	}
	item := u.items[u.selectedIdx]
	var srcW, srcH float64
	if img, ok := u.previewLRU.Get(item.Path); ok && img != nil {
		b := img.Bounds()
		srcW = float64(max(b.Dx(), 1))
		srcH = float64(max(b.Dy(), 1))
	} else {
		srcW, srcH = orientedDimensions(item, u.autoOrient)
	}
	maxUpscale := 8.0 * max(u.previewZoom, 1.0)
	bw, bh := fitToBox(srcW, srcH, cardMaxW, cardMaxH, maxUpscale)
	u.beforeW = bw
	u.beforeH = bh

	switch u.activeTab {
	case "compress", "strip_exif":
		u.afterW = bw
		u.afterH = bh
	default:
		if u.afterImgW > 0 && u.afterImgH > 0 {
			u.afterW, u.afterH = fitToBox(u.afterImgW, u.afterImgH, cardMaxW, cardMaxH, maxUpscale)
		} else {
			u.afterW = bw
			u.afterH = bh
		}
	}
	if u.fullscreenOpen {
		u.recalcFullscreenDisplayBoundsLocked()
	}
}

func (u *LiveUI) fullscreenCardBoxLocked() (float64, float64) {
	sw := u.fsStageW
	if sw <= 0 {
		if u.viewportW > 0 {
			sw = max(880, u.viewportW+180)
		} else {
			sw = 1120
		}
	}
	sh := u.fsStageH
	if sh <= 0 {
		if u.viewportH > 0 {
			sh = max(520, u.viewportH-80)
		} else {
			sh = 680
		}
	}
	z := u.fullscreenZoom
	if z <= 0 {
		z = 1.0
	}
	var baseW float64
	if u.fullscreenMode == "after" || u.fullscreenMode == "before" {
		baseW = max(320.0, sw-32-28)
	} else {
		baseW = max(260.0, (sw-32-16-56)/2.0)
	}
	baseH := max(240.0, sh-32-44)
	return clampFloat(baseW*z, 220, 3200), clampFloat(baseH*z, 220, 3200)
}

func (u *LiveUI) recalcFullscreenDisplayBoundsLocked() {
	cardMaxW, cardMaxH := u.fullscreenCardBoxLocked()
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		u.fsBeforeW = min(cardMaxW, 480)
		u.fsBeforeH = min(cardMaxH, 480)
		u.fsAfterW = u.fsBeforeW
		u.fsAfterH = u.fsBeforeH
		return
	}
	item := u.items[u.selectedIdx]
	var srcW, srcH float64
	if img, ok := u.previewLRU.Get(item.Path); ok && img != nil {
		b := img.Bounds()
		srcW = float64(max(b.Dx(), 1))
		srcH = float64(max(b.Dy(), 1))
	} else {
		srcW, srcH = orientedDimensions(item, u.autoOrient)
	}
	maxUpscale := 8.0 * max(u.fullscreenZoom, 1.0)
	bw, bh := fitToBox(srcW, srcH, cardMaxW, cardMaxH, maxUpscale)
	u.fsBeforeW = bw
	u.fsBeforeH = bh

	switch u.activeTab {
	case "compress", "strip_exif":
		u.fsAfterW = bw
		u.fsAfterH = bh
	default:
		if u.afterImgW > 0 && u.afterImgH > 0 {
			u.fsAfterW, u.fsAfterH = fitToBox(u.afterImgW, u.afterImgH, cardMaxW, cardMaxH, maxUpscale)
		} else {
			u.fsAfterW = bw
			u.fsAfterH = bh
		}
	}
}

func (u *LiveUI) syncSelectedPreviewFromCacheLocked() {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		u.beforePreview = ""
		u.afterPreview = ""
		u.afterSummary = ""
		u.afterImgW = 0
		u.afterImgH = 0
		u.recalcPreviewDisplayBoundsLocked()
		return
	}
	item := u.items[u.selectedIdx]
	if asset, ok := u.beforeAssets.Get(item.Path); ok {
		u.beforePreview = asset
	} else {
		u.beforePreview = ""
	}

	switch u.activeTab {
	case "compress":
		u.afterPreview = u.beforePreview
		targetFmt := u.resolvedTargetFormatLocked(item)
		u.afterTransparent = targetFmt == imgproc.FormatPNG || targetFmt == imgproc.FormatWebP || targetFmt == imgproc.FormatAVIF
		if targetFmt == imgproc.FormatSVG {
			u.afterSummary = "SVG • Minify"
		} else {
			u.afterSummary = fmt.Sprintf("%s • Q%d%% • %s", strings.ToUpper(string(targetFmt)), u.quality, u.t("preview.estimating"))
		}
		u.afterImgW = 0
		u.afterImgH = 0
	case "strip_exif":
		u.afterPreview = u.beforePreview
		u.afterTransparent = false
		if item.Meta.HasPrivacyRisk() {
			u.afterSummary = fmt.Sprintf("0 EXIF/GPS tags (was %d)", item.Meta.TagCount)
		} else {
			u.afterSummary = "Clean • 0 metadata tags"
		}
		u.afterImgW = 0
		u.afterImgH = 0
	case "resize_crop":
		u.afterTransparent = false
		outW, outH := u.computeTargetCropResizeDimsLocked(item)
		u.afterSummary = fmt.Sprintf("%dx%d px", outW, outH)
		u.afterImgW = float64(outW)
		u.afterImgH = float64(outH)
	case "remove_bg":
		u.afterTransparent = u.bgFill == "transparent"
		u.afterSummary = fmt.Sprintf("%s • %s", strings.ToUpper(u.bgFill), u.t("tab.remove_bg"))
		u.afterImgW = 0
		u.afterImgH = 0
	case "edit":
		item := u.currentItemLocked()
		opCount := 0
		if item != nil {
			opCount = len(item.Edits.ActiveOps())
		}
		u.afterTransparent = false
		u.afterSummary = fmt.Sprintf("%s • %d ops", u.t("tab.edit"), opCount)
		u.afterImgW = 0
		u.afterImgH = 0
	}
	u.recalcPreviewDisplayBoundsLocked()
}

func (u *LiveUI) resolvedTargetFormatLocked(item imgproc.ImageItem) imgproc.ImageFormat {
	targetFmt := u.targetFormat
	if u.compressMode == "compress_only" || targetFmt == imgproc.FormatOriginal {
		targetFmt = item.Format
	}
	if targetFmt == "" {
		targetFmt = imgproc.FormatWebP
	}
	return targetFmt
}

func (u *LiveUI) computeTargetCropResizeDimsLocked(item imgproc.ImageItem) (int, int) {
	rw, _ := strconv.Atoi(u.resizeW)
	rh, _ := strconv.Atoi(u.resizeH)
	rp, _ := strconv.ParseFloat(u.resizePct, 64)
	return imgproc.ComputeOutputDimensions(
		item.Width,
		item.Height,
		item.Meta.Orientation,
		item.RotateDeg,
		u.autoOrient,
		item.Crop,
		imgproc.ResizeSpec{
			Mode:       u.resizeMode,
			Width:      rw,
			Height:     rh,
			Percent:    rp,
			KeepAspect: true,
		},
	)
}

func (u *LiveUI) visibleQueueRangeLocked() (int, int) {
	total := len(u.items)
	if total == 0 {
		return 0, 0
	}
	start := u.queuePage * queuePageSize
	if start >= total {
		start = max(0, ((total-1)/queuePageSize)*queuePageSize)
	}
	end := min(start+queuePageSize, total)
	return start, end
}

func (u *LiveUI) scheduleThumbsLocked(session *pluginapi.UISession) {
	if u.closed || session == nil || session.AssetsDir() == "" {
		return
	}
	start, end := u.visibleQueueRangeLocked()
	need := false
	for i := start; i < end && (i-start) < maxThumbAssetsOnDisk; i++ {
		if _, ok := u.thumbAssets.Get(u.items[i].Path); !ok {
			need = true
			break
		}
	}
	if !need {
		return
	}
	u.thumbPending = true
	if u.thumbWorkerRunning {
		return
	}
	u.thumbWorkerRunning = true
	tCtx, tCancel := context.WithCancel(u.sessionCtx)
	u.thumbCancel = tCancel
	u.wg.Add(1)
	go u.runThumbWorker(tCtx, session)
}

func (u *LiveUI) runThumbWorker(ctx context.Context, session *pluginapi.UISession) {
	defer u.wg.Done()
	for {
		if ctx.Err() != nil {
			u.mu.Lock()
			u.thumbWorkerRunning = false
			u.mu.Unlock()
			return
		}
		u.mu.Lock()
		if u.closed {
			u.thumbWorkerRunning = false
			u.mu.Unlock()
			return
		}
		u.thumbPending = false
		start, end := u.visibleQueueRangeLocked()
		var pending []imgproc.ImageItem
		for i := start; i < end && len(pending) < maxThumbAssetsOnDisk; i++ {
			it := u.items[i]
			if _, ok := u.thumbAssets.Get(it.Path); !ok {
				pending = append(pending, it)
			}
		}
		if len(pending) == 0 {
			u.thumbWorkerRunning = false
			u.mu.Unlock()
			return
		}
		autoOrient := u.autoOrient
		assetsDir := session.AssetsDir()
		u.mu.Unlock()

		updated := false
		for _, it := range pending {
			if ctx.Err() != nil {
				break
			}
			img, _, err := imgproc.DecodeImage(it.Path, 64, 64)
			if err != nil {
				continue
			}
			if autoOrient && it.Meta.Orientation > 1 {
				img = imgproc.ApplyOrientation(img, it.Meta.Orientation)
			}
			thumb := imaging.Fit(img, 48, 48, imaging.Linear)
			data, err := encodeFastPNG(thumb)
			if err != nil {
				continue
			}
			name := fmt.Sprintf("thumb_%s.png", pathHash(it.Path))
			if writeAssetAtomic(assetsDir, name, data) != nil {
				continue
			}

			u.mu.Lock()
			stillPresent := !u.closed
			if stillPresent {
				stillPresent = false
				for _, cur := range u.items {
					if cur.Path == it.Path {
						stillPresent = true
						break
					}
				}
			}
			var evicted []string
			if stillPresent {
				evicted = u.thumbAssets.Put(it.Path, name)
				updated = true
			} else {
				evicted = []string{name}
			}
			u.mu.Unlock()

			removeAssetFiles(assetsDir, evicted)
		}
		if updated && ctx.Err() == nil {
			u.renderThrottled(session, true)
		}
		u.mu.Lock()
		if !u.thumbPending || u.closed || ctx.Err() != nil {
			u.thumbWorkerRunning = false
			u.mu.Unlock()
			return
		}
		u.mu.Unlock()
	}
}

func (u *LiveUI) schedulePreviewLocked(delay time.Duration, session *pluginapi.UISession) {
	if u.closed || session == nil || len(u.items) == 0 {
		return
	}
	u.previewGen++
	gen := u.previewGen
	if u.previewTimer != nil {
		u.previewTimer.Stop()
		u.previewTimer = nil
	}
	if u.previewCancel != nil {
		u.previewCancel()
		u.previewCancel = nil
	}
	if delay <= 0 {
		u.triggerPreviewWorkerLocked(session)
		return
	}
	u.previewTimer = time.AfterFunc(delay, func() {
		u.mu.Lock()
		if u.closed || u.previewGen != gen || len(u.items) == 0 {
			u.mu.Unlock()
			return
		}
		u.triggerPreviewWorkerLocked(session)
		u.mu.Unlock()
	})
}

func (u *LiveUI) triggerPreviewWorkerLocked(session *pluginapi.UISession) {
	if u.closed {
		return
	}
	u.previewPending = true
	if u.previewWorkerRunning {
		return
	}
	u.previewWorkerRunning = true
	u.wg.Add(1)
	go u.runPreviewWorker(session)
}

type previewJobSnapshot struct {
	gen             uint64
	item            imgproc.ImageItem
	activeTab       string
	compressMode    string
	targetFormat    imgproc.ImageFormat
	quality         int
	maxSizePreset   string
	autoDownscale   bool
	autoOrient      bool
	resizeMode      imgproc.ResizeMode
	resizeW         int
	resizeH         int
	resizePct       float64
	outW            int
	outH            int
	bgMode                 imgproc.BGRemoveMode
	bgTolerance            int
	bgFeather              int
	bgFill                 string
	bgColorHex             string
	bgGradHex2             string
	bgGradAngle            int
	bgImagePath            string
	bgImageBlur            int
	bgKeyHex               string
	bgDecontaminate        bool
	bgEdgeShift            int
	edits                  imgproc.EditStack
	dataDir                string
	sharedToolsDir         string
	customModelPath        string
	customInpaintModelPath string
	customRTPath           string
	removeBGLabel          string
	editLabel              string
	previewImg             image.Image
	beforeAsset            string
	afterSeq               uint64
	assetsDir              string
}

func (u *LiveUI) runPreviewWorker(session *pluginapi.UISession) {
	defer u.wg.Done()
	for {
		u.mu.Lock()
		if u.closed || !u.previewPending || len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
			u.previewPending = false
			u.previewWorkerRunning = false
			u.mu.Unlock()
			return
		}
		u.previewPending = false
		item := u.items[u.selectedIdx]
		rw, _ := strconv.Atoi(u.resizeW)
		rh, _ := strconv.Atoi(u.resizeH)
		rp, _ := strconv.ParseFloat(u.resizePct, 64)
		outW, outH := u.computeTargetCropResizeDimsLocked(item)
		ctx, cancel := context.WithCancel(u.sessionCtx)
		u.previewCancel = cancel

		cachedPreview, _ := u.previewLRU.Get(item.Path)
		beforeAsset, _ := u.beforeAssets.Get(item.Path)
		u.assetSeq++
		nextAfterSeq := u.assetSeq

		snap := previewJobSnapshot{
			gen:                    u.previewGen,
			item:                   item,
			activeTab:              u.activeTab,
			compressMode:           u.compressMode,
			targetFormat:           u.resolvedTargetFormatLocked(item),
			quality:                u.quality,
			maxSizePreset:          u.maxSizePreset,
			autoDownscale:          u.autoDownscale,
			autoOrient:             u.autoOrient,
			resizeMode:             u.resizeMode,
			resizeW:                rw,
			resizeH:                rh,
			resizePct:              rp,
			outW:                   outW,
			outH:                   outH,
			bgMode:                 u.bgMode,
			bgTolerance:            u.bgTolerance,
			bgFeather:              u.bgFeather,
			bgFill:                 u.bgFill,
			bgColorHex:             u.bgColorHex,
			bgGradHex2:             u.bgGradHex2,
			bgGradAngle:            u.bgGradAngle,
			bgImagePath:            u.bgImagePath,
			bgImageBlur:            u.bgImageBlur,
			bgKeyHex:               u.bgKeyHex,
			bgDecontaminate:        u.bgDecontaminate,
			bgEdgeShift:            u.bgEdgeShift,
			edits:                  item.Edits.Clone(),
			dataDir:                u.dataDir,
			sharedToolsDir:         u.sharedToolsDir,
			customModelPath:        u.customModelPath,
			customInpaintModelPath: u.customInpaintModelPath,
			customRTPath:           u.customRTPath,
			removeBGLabel:          u.t("tab.remove_bg"),
			editLabel:              u.t("tab.edit"),
			previewImg:             cachedPreview,
			beforeAsset:            beforeAsset,
			afterSeq:               nextAfterSeq,
			assetsDir:              session.AssetsDir(),
		}
		u.mu.Unlock()

		res := executePreviewJob(ctx, snap)
		wasCanceled := ctx.Err() != nil
		cancel()

		u.mu.Lock()
		if u.previewGen == snap.gen {
			u.previewCancel = nil
		}
		didUpdate := false
		var toRemove []string
		if !u.closed && u.previewGen == snap.gen && !wasCanceled && u.selectedIdx >= 0 && u.selectedIdx < len(u.items) && u.items[u.selectedIdx].Path == snap.item.Path {
			didUpdate = true
			if res.previewImg != nil {
				u.previewLRU.Put(snap.item.Path, res.previewImg)
			}
			if res.beforeAsset != "" {
				evicted := u.beforeAssets.Put(snap.item.Path, res.beforeAsset)
				toRemove = append(toRemove, evicted...)
				u.beforePreview = res.beforeAsset
			}
			if res.reuseBeforeForAfter {
				u.afterPreview = u.beforePreview
			} else if res.afterAsset != "" {
				if u.afterSlotFile != "" && u.afterSlotFile != res.afterAsset {
					toRemove = append(toRemove, u.afterSlotFile)
				}
				u.afterSlotFile = res.afterAsset
				u.afterPreview = res.afterAsset
			}
			if res.afterSummary != "" {
				u.afterSummary = res.afterSummary
			}
			if res.afterImgW > 0 && res.afterImgH > 0 {
				u.afterImgW = res.afterImgW
				u.afterImgH = res.afterImgH
			}
			if snap.activeTab == "edit" {
				u.editPreviewErr = res.editPreviewErr
				u.afterTransparent = res.afterTransparent
			}
			u.recalcPreviewDisplayBoundsLocked()
		} else {
			// Discard unused assets created by canceled/stale preview run.
			if res.afterAsset != "" {
				toRemove = append(toRemove, res.afterAsset)
			}
			if res.beforeAsset != "" {
				toRemove = append(toRemove, res.beforeAsset)
			}
		}
		morePending := u.previewPending && !u.closed
		if !morePending {
			u.previewWorkerRunning = false
		}
		u.mu.Unlock()

		removeAssetFiles(snap.assetsDir, toRemove)

		if didUpdate {
			_ = u.renderSession(session)
		}

		if !morePending {
			return
		}
	}
}

type previewJobResult struct {
	previewImg          image.Image
	beforeAsset         string
	reuseBeforeForAfter bool
	afterAsset          string
	afterSummary        string
	afterImgW           float64
	afterImgH           float64
	afterTransparent    bool
	editPreviewErr      string
}

func executePreviewJob(ctx context.Context, snap previewJobSnapshot) previewJobResult {
	var out previewJobResult
	if ctx.Err() != nil {
		return out
	}

	previewImg := snap.previewImg
	if previewImg == nil {
		decoded, _, err := imgproc.DecodeImage(snap.item.Path, previewBitmapMaxDim, previewBitmapMaxDim)
		if err != nil || ctx.Err() != nil {
			return out
		}
		if snap.autoOrient && snap.item.Meta.Orientation > 1 {
			decoded = imgproc.ApplyOrientation(decoded, snap.item.Meta.Orientation)
		}
		b := decoded.Bounds()
		if max(b.Dx(), b.Dy()) > previewBitmapMaxDim {
			previewImg = imaging.Fit(decoded, previewBitmapMaxDim, previewBitmapMaxDim, imaging.Linear)
		} else {
			previewImg = decoded
		}
		out.previewImg = previewImg
	}

	if snap.beforeAsset == "" && snap.assetsDir != "" && previewImg != nil {
		if data, err := encodeFastPNG(previewImg); err == nil {
			name := fmt.Sprintf("before_%s.png", pathHash(snap.item.Path))
			if writeAssetAtomic(snap.assetsDir, name, data) == nil {
				out.beforeAsset = name
			}
		}
	}

	if ctx.Err() != nil {
		return out
	}

	switch snap.activeTab {
	case "compress":
		out.reuseBeforeForAfter = true
		if snap.targetFormat == imgproc.FormatSVG {
			out.afterSummary = "SVG • Minify"
			return out
		}
		estBytes, exact := estimateCompressedSize(ctx, previewImg, snap.item, snap.targetFormat, snap.quality, snap.maxSizePreset, snap.autoDownscale)
		if ctx.Err() != nil {
			return out
		}
		if estBytes > 0 {
			prefix := "~"
			if exact {
				prefix = ""
			}
			out.afterSummary = fmt.Sprintf("%s • Q%d%% • %s%s", strings.ToUpper(string(snap.targetFormat)), snap.quality, prefix, humanBytes(estBytes))
		} else {
			out.afterSummary = fmt.Sprintf("%s • Q%d%%", strings.ToUpper(string(snap.targetFormat)), snap.quality)
		}

	case "strip_exif":
		out.reuseBeforeForAfter = true

	case "resize_crop":
		if previewImg == nil {
			return out
		}
		afterImg := imgproc.ApplyRotateCropResize(previewImg, snap.item.Crop, snap.item.RotateDeg, snap.item.FlipH, imgproc.ResizeSpec{
			Mode: imgproc.ResizeNone,
		})
		if snap.resizeMode == imgproc.ResizeExact && (snap.resizeW > 0 || snap.resizeH > 0) {
			aw, ah := imgproc.ComputeOutputDimensions(
				afterImg.Bounds().Dx(),
				afterImg.Bounds().Dy(),
				1,
				0,
				false,
				imgproc.DefaultCropRect(),
				imgproc.ResizeSpec{Mode: imgproc.ResizeExact, Width: snap.resizeW, Height: snap.resizeH},
			)
			fw, fh := fitToBox(float64(aw), float64(ah), previewBitmapMaxDim, previewBitmapMaxDim, 1.0)
			afterImg = imaging.Resize(afterImg, max(1, int(math.Round(fw))), max(1, int(math.Round(fh))), imaging.Linear)
		}
		if snap.assetsDir != "" {
			if data, err := encodeFastPNG(afterImg); err == nil {
				name := fmt.Sprintf("after_%d.png", snap.afterSeq)
				if writeAssetAtomic(snap.assetsDir, name, data) == nil {
					out.afterAsset = name
				}
			}
		}
		out.afterImgW = float64(max(snap.outW, 1))
		out.afterImgH = float64(max(snap.outH, 1))
		out.afterSummary = fmt.Sprintf("%dx%d px", snap.outW, snap.outH)

	case "remove_bg":
		if previewImg == nil {
			return out
		}
		kr, kg, kb := uint8(255), uint8(255), uint8(255)
		if c, err := imgproc.ParseHexColor(snap.bgKeyHex); err == nil {
			kr, kg, kb = c.R, c.G, c.B
		}
		spec := imgproc.BGRemoveSpec{
			Mode:               snap.bgMode,
			Tolerance:          snap.bgTolerance,
			Feather:            snap.bgFeather,
			KeyR:               kr,
			KeyG:               kg,
			KeyB:               kb,
			BgFill:             snap.bgFill,
			BgColorHex:         snap.bgColorHex,
			BgGradHex2:         snap.bgGradHex2,
			BgGradAngle:        snap.bgGradAngle,
			BgImagePath:        snap.bgImagePath,
			BgImageBlur:        float64(snap.bgImageBlur),
			DecontaminateEdges: snap.bgDecontaminate,
			EdgeShift:          snap.bgEdgeShift,
			ModelPath:          snap.customModelPath,
			RuntimePath:        snap.customRTPath,
			DataDir:            snap.dataDir,
			SharedToolsDir:     snap.sharedToolsDir,
		}
		var afterImg image.Image = previewImg
		if snap.bgMode == imgproc.BGRemoveAISubject {
			fg, err := imgproc.RemoveBackgroundAI(ctx, previewImg, spec, snap.dataDir)
			if err != nil {
				if errors.Is(err, imgproc.ErrMissingAIModel) {
					out.reuseBeforeForAfter = true
					out.afterSummary = "AI Model Required"
					return out
				}
				if errors.Is(err, imgproc.ErrInvalidAIModel) {
					out.reuseBeforeForAfter = true
					out.afterSummary = "Invalid AI model"
					return out
				}
				if ctx.Err() != nil {
					return out
				}
				out.reuseBeforeForAfter = true
				out.afterSummary = err.Error()
				return out
			}
			comp, cerr := imgproc.CompositeBackgroundWithSpec(ctx, fg, spec)
			if cerr != nil {
				if ctx.Err() != nil {
					return out
				}
				out.reuseBeforeForAfter = true
				out.afterSummary = cerr.Error()
				return out
			}
			afterImg = comp
		} else if fg, err := imgproc.RemoveBackgroundPureGo(ctx, previewImg, spec); err == nil {
			comp, cerr := imgproc.CompositeBackgroundWithSpec(ctx, fg, spec)
			if cerr != nil {
				if ctx.Err() != nil {
					return out
				}
				out.reuseBeforeForAfter = true
				out.afterSummary = cerr.Error()
				return out
			}
			afterImg = comp
		}
		if ctx.Err() != nil {
			return out
		}
		if snap.assetsDir != "" {
			if data, err := encodeFastPNG(afterImg); err == nil {
				name := fmt.Sprintf("after_%d.png", snap.afterSeq)
				if writeAssetAtomic(snap.assetsDir, name, data) == nil {
					out.afterAsset = name
				}
			}
		}
		ab := afterImg.Bounds()
		out.afterImgW = float64(max(ab.Dx(), 1))
		out.afterImgH = float64(max(ab.Dy(), 1))
		out.afterSummary = fmt.Sprintf("%s • %s", strings.ToUpper(snap.bgFill), snap.removeBGLabel)

	case "edit":
		if previewImg == nil {
			return out
		}
		workImg := imgproc.ApplyRotateCropResize(previewImg, snap.item.Crop, snap.item.RotateDeg, snap.item.FlipH, imgproc.ResizeSpec{
			Mode: imgproc.ResizeNone,
		})
		aiSpec := imgproc.InpaintAISpec{
			ModelPath:      snap.customInpaintModelPath,
			RuntimePath:    snap.customRTPath,
			DataDir:        snap.dataDir,
			SharedToolsDir: snap.sharedToolsDir,
		}
		afterImg, err := imgproc.ApplyEditStack(ctx, workImg, snap.edits, aiSpec)
		if err != nil {
			out.reuseBeforeForAfter = true
			if errors.Is(err, imgproc.ErrMissingInpaintModel) {
				out.afterSummary = "Inpaint AI Model Required"
				out.editPreviewErr = "Inpaint AI Model Required"
				return out
			}
			if errors.Is(err, imgproc.ErrInvalidAIModel) {
				out.afterSummary = "Invalid Inpaint AI model"
				out.editPreviewErr = "Invalid Inpaint AI model"
				return out
			}
			if ctx.Err() != nil {
				return out
			}
			out.afterSummary = mapImgprocError(nil, err)
			out.editPreviewErr = out.afterSummary
			return out
		}
		if ctx.Err() != nil {
			return out
		}
		out.afterTransparent = imageHasTransparency(afterImg)
		if snap.assetsDir != "" {
			if data, err := encodeFastPNG(afterImg); err == nil {
				name := fmt.Sprintf("after_%d.png", snap.afterSeq)
				if writeAssetAtomic(snap.assetsDir, name, data) == nil {
					out.afterAsset = name
				}
			}
		}
		ab := afterImg.Bounds()
		out.afterImgW = float64(max(ab.Dx(), 1))
		out.afterImgH = float64(max(ab.Dy(), 1))
		out.afterSummary = fmt.Sprintf("%s • %d ops", snap.editLabel, len(snap.edits.ActiveOps()))
	}
	return out
}

func estimateCompressedSize(
	ctx context.Context,
	estImg image.Image,
	item imgproc.ImageItem,
	targetFmt imgproc.ImageFormat,
	quality int,
	maxSizePreset string,
	autoDownscale bool,
) (int64, bool) {
	if estImg == nil || ctx.Err() != nil {
		return 0, false
	}
	eb := estImg.Bounds()
	estPixels := float64(max(eb.Dx()*eb.Dy(), 1))
	origPixels := float64(max(item.Width*item.Height, 1))
	scaleFactor := 1.0
	exact := true
	if origPixels > estPixels*1.05 {
		scaleFactor = math.Pow(origPixels/estPixels, 0.85)
		exact = false
	}

	var maxBytes int64
	switch maxSizePreset {
	case "500kb":
		maxBytes = 500 * 1024
	case "1mb":
		maxBytes = 1024 * 1024
	case "2mb":
		maxBytes = 2 * 1024 * 1024
	case "5mb":
		maxBytes = 5 * 1024 * 1024
	}

	opts := imgproc.EncodeOptions{
		Quality:     quality,
		FastPreview: true,
	}

	if maxBytes > 0 {
		scaledMax := max(1024, int64(float64(maxBytes)/scaleFactor))
		if b, err := imgproc.EncodeWithinTargetBytesWithOptions(ctx, estImg, targetFmt, opts, scaledMax, autoDownscale); err == nil {
			est := int64(float64(len(b)) * scaleFactor)
			if est > maxBytes {
				est = maxBytes
			}
			return est, exact
		}
	}

	var encBuf bytes.Buffer
	if err := imgproc.EncodeImageWithOptions(&encBuf, estImg, targetFmt, opts); err != nil {
		return 0, false
	}
	return int64(float64(encBuf.Len()) * scaleFactor), exact
}

func encodeFastPNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeAssetAtomic(assetsDir, name string, data []byte) error {
	if assetsDir == "" || name == "" {
		return os.ErrInvalid
	}
	tmp, err := os.CreateTemp(assetsDir, ".asset-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	targetPath := filepath.Join(assetsDir, name)
	if err := os.Rename(tmpName, targetPath); err != nil {
		if runtime.GOOS == "windows" {
			_ = os.Remove(targetPath)
			if err2 := os.Rename(tmpName, targetPath); err2 == nil {
				cleanup = false
				return nil
			}
		}
		return err
	}
	cleanup = false
	return nil
}

func removeAssetFiles(assetsDir string, names []string) {
	if assetsDir == "" || len(names) == 0 {
		return
	}
	for _, n := range names {
		if n != "" {
			_ = os.Remove(filepath.Join(assetsDir, n))
		}
	}
}

func pathHash(p string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(p))
	return fmt.Sprintf("%x", h.Sum64())
}

func (u *LiveUI) handleCropDragLocked(event pluginapi.UIEvent) {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) || u.beforeW <= 0 || u.beforeH <= 0 {
		return
	}
	parts := strings.Split(event.Value, ",")
	c := u.items[u.selectedIdx].Crop
	switch len(parts) {
	case 2:
		x, err1 := strconv.ParseFloat(parts[0], 64)
		y, err2 := strconv.ParseFloat(parts[1], 64)
		if err1 == nil && err2 == nil {
			c.X = x / u.beforeW
			c.Y = y / u.beforeH
		}
	case 4:
		x, err1 := strconv.ParseFloat(parts[0], 64)
		y, err2 := strconv.ParseFloat(parts[1], 64)
		w, err3 := strconv.ParseFloat(parts[2], 64)
		h, err4 := strconv.ParseFloat(parts[3], 64)
		if err1 == nil && err2 == nil && err3 == nil && err4 == nil {
			c.X = x / u.beforeW
			c.Y = y / u.beforeH
			c.W = w / u.beforeW
			c.H = h / u.beforeH
		}
	}
	u.items[u.selectedIdx].Crop = c.Clamp()
}

func imageHasTransparency(img image.Image) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	if b.Empty() {
		return false
	}
	stepX := max(1, b.Dx()/64)
	stepY := max(1, b.Dy()/64)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xffff {
				return true
			}
		}
	}
	return false
}

func centeredAspectCrop(item imgproc.ImageItem, targetAspect float64, autoOrient bool) imgproc.CropRect {
	w, h := float64(item.Width), float64(item.Height)
	if autoOrient && item.Meta.Orientation >= 5 && item.Meta.Orientation <= 8 {
		w, h = h, w
	}
	if item.RotateDeg%180 != 0 {
		w, h = h, w
	}
	if w <= 0 || h <= 0 || targetAspect <= 0 {
		return imgproc.DefaultCropRect()
	}
	imgAspect := w / h
	var nw, nh float64
	if imgAspect > targetAspect {
		nh = 0.9
		nw = nh * targetAspect / imgAspect
	} else {
		nw = 0.9
		nh = nw * imgAspect / targetAspect
	}
	return imgproc.CropRect{
		X: (1 - nw) / 2,
		Y: (1 - nh) / 2,
		W: nw,
		H: nh,
	}.Clamp()
}

func (u *LiveUI) applyAspectToSelectedLocked(rw, rh float64) {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) || u.beforeW <= 0 || u.beforeH <= 0 || rw <= 0 || rh <= 0 {
		return
	}
	imgAspect := u.beforeW / u.beforeH
	targetAspect := rw / rh
	var nw, nh float64
	if imgAspect > targetAspect {
		nh = 0.9
		nw = nh * targetAspect / imgAspect
	} else {
		nw = 0.9
		nh = nw * imgAspect / targetAspect
	}
	u.items[u.selectedIdx].Crop = imgproc.CropRect{
		X: (1 - nw) / 2,
		Y: (1 - nh) / 2,
		W: nw,
		H: nh,
	}.Clamp()
}

func (u *LiveUI) sampleOriginalColorAtLocked(nx, ny float64) (string, bool) {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
		return "", false
	}
	img, ok := u.previewLRU.Get(u.items[u.selectedIdx].Path)
	if !ok || img == nil {
		return "", false
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return "", false
	}
	px := b.Min.X + clampInt(int(math.Round(nx*float64(b.Dx()-1))), 0, b.Dx()-1)
	py := b.Min.Y + clampInt(int(math.Round(ny*float64(b.Dy()-1))), 0, b.Dy()-1)
	c := color.NRGBAModel.Convert(img.At(px, py)).(color.NRGBA)
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B), true
}

func (u *LiveUI) buildBatchSpecLocked() imgproc.BatchSpec {
	itemsCopy := make([]imgproc.ImageItem, len(u.items))
	for i := range u.items {
		itemsCopy[i] = u.items[i]
		itemsCopy[i].Edits = u.items[i].Edits.Clone()
	}

	outDir := imgproc.ExpandHomePath(u.outDir)
	if outDir == "" && len(itemsCopy) > 0 {
		outDir = filepath.Join(filepath.Dir(itemsCopy[0].Path), "mtools-image-out")
	}

	kr, kg, kb := uint8(255), uint8(255), uint8(255)
	if c, err := imgproc.ParseHexColor(u.bgKeyHex); err == nil {
		kr, kg, kb = c.R, c.G, c.B
	}

	spec := imgproc.BatchSpec{
		Mode:        u.activeTab,
		Items:       itemsCopy,
		Quality:     u.quality,
		AutoOrient:  u.autoOrient,
		PreserveICC: u.preserveICC,
		OutDir:      outDir,
		Suffix:      u.suffix,
		ApplyEdits:  u.applyEditsToExport,
		BGRemove: imgproc.BGRemoveSpec{
			Mode:               u.bgMode,
			Tolerance:          u.bgTolerance,
			Feather:            u.bgFeather,
			KeyR:               kr,
			KeyG:               kg,
			KeyB:               kb,
			BgFill:             u.bgFill,
			BgColorHex:         u.bgColorHex,
			BgGradHex2:         u.bgGradHex2,
			BgGradAngle:        u.bgGradAngle,
			BgImagePath:        u.bgImagePath,
			BgImageBlur:        float64(u.bgImageBlur),
			DecontaminateEdges: u.bgDecontaminate,
			EdgeShift:          u.bgEdgeShift,
			ModelPath:          u.customModelPath,
			RuntimePath:        u.customRTPath,
			DataDir:            u.dataDir,
			SharedToolsDir:     u.sharedToolsDir,
		},
		EditAI: imgproc.InpaintAISpec{
			ModelPath:      u.customInpaintModelPath,
			RuntimePath:    u.customRTPath,
			DataDir:        u.dataDir,
			SharedToolsDir: u.sharedToolsDir,
		},
	}

	switch u.activeTab {
	case "compress":
		targetFmt := u.targetFormat
		if u.compressMode == "compress_only" {
			targetFmt = imgproc.FormatOriginal
		}
		var maxBytes int64
		switch u.maxSizePreset {
		case "500kb":
			maxBytes = 500 * 1024
		case "1mb":
			maxBytes = 1024 * 1024
		case "2mb":
			maxBytes = 2 * 1024 * 1024
		case "5mb":
			maxBytes = 5 * 1024 * 1024
		}
		spec.TargetFormat = targetFmt
		spec.TargetMaxBytes = maxBytes
		spec.AutoDownscale = u.autoDownscale
		spec.SkipIfLarger = u.skipIfLarger
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}

	case "resize_crop":
		rw, _ := strconv.Atoi(u.resizeW)
		rh, _ := strconv.Atoi(u.resizeH)
		rp, _ := strconv.ParseFloat(u.resizePct, 64)
		spec.TargetFormat = imgproc.FormatOriginal
		spec.Resize = imgproc.ResizeSpec{
			Mode:       u.resizeMode,
			Width:      rw,
			Height:     rh,
			Percent:    rp,
			KeepAspect: true,
		}

	case "strip_exif":
		spec.TargetFormat = imgproc.FormatOriginal
		spec.StripMetadata = true
		spec.LosslessStrip = u.losslessStrip
		spec.Overwrite = u.overwrite
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}

	case "remove_bg":
		spec.TargetFormat = imgproc.FormatOriginal
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}

	case "edit":
		spec.TargetFormat = imgproc.FormatOriginal
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}

	default:
		spec.TargetFormat = imgproc.FormatOriginal
		spec.Resize = imgproc.ResizeSpec{Mode: imgproc.ResizeNone}
	}

	return spec
}

func (u *LiveUI) formatAIDownloadError(err error) string {
	switch {
	case errors.Is(err, imgproc.ErrChecksumMismatch):
		return u.t("bg.ai_download_err_checksum")
	case errors.Is(err, imgproc.ErrInvalidOutputDir):
		return u.t("bg.ai_download_err_dir")
	case errors.Is(err, imgproc.ErrUnsupportedFormat):
		return u.t("bg.ai_download_err_format")
	default:
		return u.t("bg.ai_download_err_network")
	}
}

func (u *LiveUI) runDownloadAIModel(ctx context.Context, session *pluginapi.UISession) {
	defer u.wg.Done()
	u.mu.Lock()
	sharedDir := u.sharedToolsDir
	if sharedDir == "" && session != nil {
		sharedDir = session.SharedToolsDir()
	}
	dataDir := u.dataDir
	customModel := u.customModelPath
	customRT := u.customRTPath
	u.mu.Unlock()

	modelPath, rtPath, err := imgproc.FetchAIModelAndRuntimePaths(
		ctx,
		sharedDir,
		dataDir,
		customModel,
		customRT,
		imgproc.ModelFetcherConfig{},
		func(done, total float64, stage string) {
			u.mu.Lock()
			u.progressDone = int(done)
			u.progressTotal = max(int(total), 1)
			u.progressMsg = stage
			u.mu.Unlock()
			u.renderThrottled(session, false)
		},
	)

	u.mu.Lock()
	u.downloadingAI = false
	if !u.downloadingInpaint {
		u.downloadCancel = nil
	}
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			u.errorMsg = u.formatAIDownloadError(err)
			if session != nil {
				session.Logger().Error("ai model download failed", "error", pluginapi.RedactString(err.Error()))
			}
		} else if session != nil {
			session.Logger().Info("ai model download canceled")
		}
		u.progressMsg = ""
	} else {
		u.customModelPath = modelPath
		u.customRTPath = rtPath
		u.refreshAIStatusLocked()
		u.statusMsg = u.t("bg.ai_ready")
		u.progressMsg = ""
		if session != nil {
			session.Logger().Info("ai model download completed")
		}
		if len(u.items) > 0 {
			u.schedulePreviewLocked(0, session)
		}
	}
	u.mu.Unlock()
	u.renderThrottled(session, true)
}

func (u *LiveUI) runBatchJob(ctx context.Context, spec imgproc.BatchSpec, session *pluginapi.UISession) {
	defer u.wg.Done()
	if session != nil {
		session.Logger().Info("batch job started", "mode", spec.Mode, "files", len(spec.Items), "overwrite", spec.Overwrite)
	}
	res, err := imgproc.ProcessBatch(ctx, spec, func(done, total int, msg string) {
		u.mu.Lock()
		u.progressDone = done
		u.progressTotal = total
		u.progressMsg = msg
		u.mu.Unlock()
		u.renderThrottled(session, false)
	})

	var savedBytes int64
	if err == nil && res.TotalInputBytes > res.TotalOutputBytes && res.TotalOutputBytes > 0 {
		savedBytes = res.TotalInputBytes - res.TotalOutputBytes
	}

	summaryText := ""
	if err == nil {
		if savedBytes > 0 {
			summaryText = fmt.Sprintf("Processed %d image(s) • saved %s", res.Succeeded, humanBytes(savedBytes))
		} else {
			summaryText = fmt.Sprintf("Processed %d image(s)", res.Succeeded)
		}
		if res.Skipped > 0 {
			summaryText += fmt.Sprintf(" • %d skipped", res.Skipped)
		}
		if res.Failed > 0 {
			summaryText += fmt.Sprintf(" • %d failed", res.Failed)
		}
	}

	// Re-probe overwritten files OFF u.mu so UI thread / events never stall on disk I/O.
	var reprobed map[string]imgproc.ImageItem
	if err == nil && spec.Overwrite && len(spec.Items) > 0 {
		reprobed = make(map[string]imgproc.ImageItem, len(spec.Items))
		for _, it := range spec.Items {
			if ctx.Err() != nil {
				break
			}
			if probed, perr := imgproc.ProbeFile(it.Path); perr == nil {
				reprobed[it.Path] = probed
			}
		}
	}

	var histErr error
	if err == nil && u.history != nil {
		u.mu.Lock()
		u.historySeq++
		seq := u.historySeq
		u.mu.Unlock()
		histErr = u.history.Add(imgproc.HistoryItem{
			ID:          fmt.Sprintf("img-%d-%d", time.Now().UnixNano(), seq),
			Operation:   spec.Mode,
			Summary:     summaryText,
			OutputDir:   spec.OutDir,
			FileCount:   len(spec.Items),
			SavedBytes:  savedBytes,
			CompletedAt: time.Now(),
		})
	}

	u.mu.Lock()
	u.running = false
	u.cancelJob = nil
	needReload := false
	var assetsDir string
	if session != nil {
		assetsDir = session.AssetsDir()
	}
	var toRemove []string

	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, job.ErrCanceled) {
			u.statusMsg = u.t("status.canceled")
			if session != nil {
				session.Logger().Info("batch job canceled", "mode", spec.Mode)
			}
		} else {
			u.errorMsg = mapImgprocError(u, err)
			if session != nil {
				session.Logger().Error("batch job failed", "mode", spec.Mode, "error", pluginapi.RedactString(err.Error()))
			}
		}
	} else {
		u.statusMsg = summaryText
		if u.itemOutcomes == nil {
			u.itemOutcomes = make(map[string]batchOutcome, len(res.Results))
		}
		var firstOut string
		var outputsCount int
		for _, it := range res.Results {
			switch {
			case it.Err != nil:
				u.itemOutcomes[caseFoldPath(it.InputPath)] = batchOutcome{
					Status:  "failed",
					ErrText: mapImgprocError(u, it.Err),
				}
			case it.Skipped:
				u.itemOutcomes[caseFoldPath(it.InputPath)] = batchOutcome{
					Status:     "skipped",
					OutputPath: it.OutputPath,
				}
			default:
				outputsCount++
				var itemSaved int64
				if it.InputBytes > it.OutputBytes && it.OutputBytes > 0 {
					itemSaved = it.InputBytes - it.OutputBytes
				}
				u.itemOutcomes[caseFoldPath(it.InputPath)] = batchOutcome{
					Status:     "done",
					OutputPath: it.OutputPath,
					SavedBytes: itemSaved,
				}
				if firstOut == "" && it.OutputPath != "" {
					firstOut = it.OutputPath
				}
			}
		}
		if firstOut != "" && filepath.IsAbs(firstOut) && len(firstOut) <= 1024 {
			u.lastOutPath = firstOut
		}
		if session != nil {
			session.Logger().Info("batch job completed", "mode", spec.Mode, "files", len(spec.Items), "outputs", outputsCount, "failed", res.Failed, "skipped", res.Skipped, "saved_bytes", savedBytes)
			if histErr != nil {
				session.Logger().Warn("failed to record history item", "error", pluginapi.RedactString(histErr.Error()))
			}
		}
		if spec.Overwrite && len(reprobed) > 0 {
			for i := range u.items {
				p := u.items[i].Path
				if probed, ok := reprobed[p]; ok {
					probed.Crop = u.items[i].Crop
					probed.RotateDeg = u.items[i].RotateDeg
					probed.FlipH = u.items[i].FlipH
					probed.Edits = u.items[i].Edits
					u.items[i] = probed
					u.previewLRU.Delete(p)
					if f := u.beforeAssets.Delete(p); f != "" {
						toRemove = append(toRemove, f)
					}
					if f := u.thumbAssets.Delete(p); f != "" {
						toRemove = append(toRemove, f)
					}
				}
			}
			u.syncSelectedPreviewFromCacheLocked()
			needReload = true
		}
	}
	if needReload && len(u.items) > 0 && !u.closed {
		u.scheduleThumbsLocked(session)
		u.schedulePreviewLocked(0, session)
	}
	u.mu.Unlock()

	removeAssetFiles(assetsDir, toRemove)
	u.renderThrottled(session, true)
}

func splitPickerPaths(val string) []string {
	raw := strings.Split(val, "\n")
	var out []string
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func fitToBox(srcW, srcH, maxW, maxH, maxUpscale float64) (float64, float64) {
	if srcW <= 0 || srcH <= 0 {
		return maxW, maxH
	}
	scale := min(maxW/srcW, maxH/srcH)
	if maxUpscale > 0 && scale > maxUpscale {
		scale = maxUpscale
	}
	return max(1, srcW*scale), max(1, srcH*scale)
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
