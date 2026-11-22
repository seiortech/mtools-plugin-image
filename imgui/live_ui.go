package imgui

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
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
	defaultStageW       = 740.0
	defaultStageH       = 620.0
	previewBitmapMaxDim = 960
	estBitmapMaxDim     = 1024
	minPreviewZoom      = 0.5
	maxPreviewZoom      = 2.5
	maxFullscreenZoom   = 3.0
	defaultRailWidth    = float32(360)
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

	activeTab     string // "compress", "resize_crop", "strip_exif", "remove_bg"
	items         []imgproc.ImageItem
	selectedIdx   int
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

	// Capped preview & estimation bitmaps and asset filenames
	previewCache     map[string]image.Image
	estCache         map[string]image.Image
	beforeAssets     map[string]string
	thumbAssets      map[string]string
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
	afterSlot        int
	afterSlotFile    string

	// Serialized async preview & thumbnail worker state
	previewGen           uint64
	previewTimer         *time.Timer
	previewWorkerRunning bool
	previewPending       bool
	previewCancel        context.CancelFunc
	thumbWorkerRunning   bool
	thumbPending         bool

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
	bgMode          imgproc.BGRemoveMode
	bgTolerance     int
	bgFeather       int
	bgFill          string // "transparent", "white", "sage"
	customModelPath string
	customRTPath    string

	// Output & Job state
	outDir        string
	suffix        string
	running       bool
	downloadingAI bool
	progressDone  int
	progressTotal int
	progressMsg   string
	statusMsg     string
	errorMsg      string
	lastOutPath   string
	cancelJob     context.CancelFunc
}

// NewLiveUI constructs an Image Utility LiveUI controller.
func NewLiveUI(dataDir string) (*LiveUI, error) {
	cat, err := i18n.NewCatalogFromFS(localesFS, "locales")
	if err != nil {
		return nil, fmt.Errorf("load locales: %w", err)
	}
	return &LiveUI{
		catalog:       cat,
		lang:          i18n.LangEN,
		dataDir:       dataDir,
		history:       imgproc.NewHistoryStore(dataDir),
		activeTab:     "compress",
		railWidth:     defaultRailWidth,
		stageW:        defaultStageW,
		stageH:         defaultStageH,
		previewZoom:    1.0,
		fullscreenMode: "both",
		fullscreenZoom: 1.0,
		previewCache:  make(map[string]image.Image),
		estCache:      make(map[string]image.Image),
		beforeAssets:  make(map[string]string),
		thumbAssets:   make(map[string]string),
		compressMode:  "convert",
		targetFormat:  imgproc.FormatWebP,
		quality:       82,
		maxSizePreset: "none",
		autoDownscale: true,
		skipIfLarger:  true,
		resizeMode:    imgproc.ResizeNone,
		resizeW:       "1920",
		resizeH:       "1080",
		resizePct:     "50",
		cropAspect:    "free",
		losslessStrip: true,
		preserveICC:   true,
		autoOrient:    true,
		bgMode:        imgproc.BGRemoveCornerFlood,
		bgTolerance:   24,
		bgFeather:     2,
		bgFill:        "transparent",
		suffix:        "_out",
	}, nil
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

// Open initializes state from launch params and settings and returns the initial UITree.
func (u *LiveUI) Open(ctx context.Context, params pluginapi.UIOpenParams, session *pluginapi.UISession) (pluginapi.UITree, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if params.Lang != "" {
		u.lang = i18n.NormalizeLang(params.Lang)
	}
	u.initViewportLocked(params.Viewport)
	u.applySettingsLocked(params.Settings)
	u.syncSelectedPreviewFromCacheLocked()
	u.rev++
	return u.buildTreeLocked(), nil
}

// OpenWithFiles is a helper for tests or initial file preloading.
func (u *LiveUI) OpenWithFiles(ctx context.Context, params pluginapi.UIOpenParams, files []string, session *pluginapi.UISession) (pluginapi.UITree, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if params.Lang != "" {
		u.lang = i18n.NormalizeLang(params.Lang)
	}
	u.initViewportLocked(params.Viewport)
	u.applySettingsLocked(params.Settings)
	if len(files) > 0 {
		u.addPathsLocked(files)
	}
	u.syncSelectedPreviewFromCacheLocked()
	if len(u.items) > 0 && session != nil {
		u.scheduleThumbsLocked(session)
		u.schedulePreviewLocked(0, session)
	}
	u.rev++
	return u.buildTreeLocked(), nil
}

func (u *LiveUI) initViewportLocked(vp pluginapi.UIViewport) {
	if vp.Width > 0 {
		u.viewportW = float64(vp.Width)
		railW := float64(u.railWidth)
		if u.railCollapsed {
			railW = 48
		}
		u.stageW = max(360, u.viewportW-railW-48)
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
	if v := strings.TrimSpace(settings["output_dir"]); v != "" {
		u.outDir = v
	}
	if v := strings.TrimSpace(settings["ai_model_path"]); v != "" {
		u.customModelPath = v
	}
	if v := strings.TrimSpace(settings["onnx_runtime_path"]); v != "" {
		u.customRTPath = v
	}
	if v := strings.TrimSpace(settings["default_quality"]); v != "" {
		if q, err := strconv.Atoi(v); err == nil && q >= 10 && q <= 100 {
			u.quality = q
		}
	}
	if v := strings.TrimSpace(settings["auto_orient"]); v != "" {
		u.autoOrient = v == "true" || v == "1"
	}
	if v := strings.TrimSpace(settings["preserve_icc"]); v != "" {
		u.preserveICC = v == "true" || v == "1"
	}
}

// Event processes user interactions and triggers re-renders via session.Render.
// Heavy decode/encode work never blocks Event; it runs on coalesced background workers.
func (u *LiveUI) Event(ctx context.Context, event pluginapi.UIEvent, session *pluginapi.UISession) error {
	u.mu.Lock()
	u.errorMsg = ""
	shouldRender := true
	var previewDelay time.Duration = -1 // < 0 means no background preview needed

	switch event.Node {
	case "root.col":
		if event.Kind == pluginapi.UIEventShortcut {
			switch event.Value {
			case "ArrowLeft":
				if u.stepSelectedLocked(-1) {
					previewDelay = 15 * time.Millisecond
				}
			case "ArrowRight":
				if u.stepSelectedLocked(1) {
					previewDelay = 15 * time.Millisecond
				}
			case "=", "+":
				u.setPreviewZoomLocked(u.previewZoom * 1.2)
			case "-":
				u.setPreviewZoomLocked(u.previewZoom / 1.2)
			case "0":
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
				if u.fullscreenOpen {
					u.fullscreenOpen = false
				} else {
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
		if event.Kind == pluginapi.UIEventClick && u.activeTab != "resize_crop" {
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
					previewDelay = 15 * time.Millisecond
				}
			case "ArrowRight":
				if u.stepSelectedLocked(1) {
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
			case "f", "F":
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
			previewDelay = 15 * time.Millisecond
		}
	case "btn.fs_next_image":
		if u.stepSelectedLocked(1) {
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

	case "tab.mode":
		switch event.Value {
		case "compress", "resize_crop", "strip_exif", "remove_bg":
			u.activeTab = event.Value
			u.syncSelectedPreviewFromCacheLocked()
			previewDelay = 15 * time.Millisecond
		}

	case "btn.add_images", "btn.queue_add", "empty.state":
		paths := splitPickerPaths(event.Value)
		if len(paths) > 0 {
			u.addPathsLocked(paths)
			u.syncSelectedPreviewFromCacheLocked()
			u.scheduleThumbsLocked(session)
			previewDelay = 0
		}

	case "btn.prev_image", "nav.prev_image":
		if u.stepSelectedLocked(-1) {
			previewDelay = 15 * time.Millisecond
		}

	case "btn.next_image", "nav.next_image":
		if u.stepSelectedLocked(1) {
			previewDelay = 15 * time.Millisecond
		}

	case "btn.clear_all":
		u.items = nil
		u.selectedIdx = 0
		u.fullscreenOpen = false
		u.beforePreview = ""
		u.afterPreview = ""
		u.afterSummary = ""
		u.statusMsg = ""
		u.afterImgW = 0
		u.afterImgH = 0
		u.cancelPreviewLocked()
		clear(u.previewCache)
		clear(u.estCache)

	case "btn.remove_item":
		if u.removeItemAtLocked(u.selectedIdx) {
			previewDelay = 15 * time.Millisecond
		}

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
			u.syncSelectedPreviewFromCacheLocked()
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
				u.syncSelectedPreviewFromCacheLocked()
				previewDelay = 120 * time.Millisecond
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
		u.skipIfLarger = true
		u.syncSelectedPreviewFromCacheLocked()
		previewDelay = 15 * time.Millisecond
	case "preset.privacy":
		u.activeTab = "strip_exif"
		u.losslessStrip = true
		u.preserveICC = true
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
			c := u.items[u.selectedIdx].Crop
			for i := range u.items {
				u.items[i].Crop = c
			}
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
	case "chk.auto_orient":
		u.autoOrient = !u.autoOrient
		u.syncSelectedPreviewFromCacheLocked()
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
		case "transparent", "white", "sage":
			u.bgFill = event.Value
			previewDelay = 15 * time.Millisecond
		}
	case "bgfill.transparent":
		u.bgFill = "transparent"
		previewDelay = 15 * time.Millisecond
	case "bgfill.white":
		u.bgFill = "white"
		previewDelay = 15 * time.Millisecond
	case "bgfill.sage":
		u.bgFill = "sage"
		previewDelay = 15 * time.Millisecond

	case "btn.ai_locate":
		if event.Value != "" {
			u.customModelPath = strings.TrimSpace(event.Value)
		}

	case "btn.ai_download":
		if !u.downloadingAI {
			u.downloadingAI = true
			u.progressMsg = "Downloading AI model..."
			u.mu.Unlock()
			_ = u.renderSession(session)
			go u.runDownloadAIModel(session)
			return nil
		}

	case "input.outdir":
		u.outDir = strings.TrimSpace(event.Value)

	case "btn.cancel":
		if u.cancelJob != nil {
			u.cancelJob()
		}

	case "btn.run":
		if !u.running && len(u.items) > 0 {
			spec := u.buildBatchSpecLocked()
			jobCtx, cancel := context.WithCancel(context.Background())
			u.running = true
			u.cancelJob = cancel
			u.progressDone = 0
			u.progressTotal = len(spec.Items)
			u.progressMsg = u.t("action.running")
			u.statusMsg = ""
			u.errorMsg = ""
			u.mu.Unlock()
			_ = u.renderSession(session)
			go u.runBatchJob(jobCtx, spec, session)
			return nil
		}

	default:
		var dynamicChanged bool
		shouldRender, dynamicChanged = u.handleDynamicQueueEventLocked(event)
		if dynamicChanged {
			previewDelay = 15 * time.Millisecond
		}
	}

	if previewDelay >= 0 && len(u.items) > 0 {
		u.schedulePreviewLocked(previewDelay, session)
	}
	u.mu.Unlock()
	if !shouldRender {
		return nil
	}
	return u.renderSession(session)
}

func (u *LiveUI) renderSession(session *pluginapi.UISession) error {
	u.renderMu.Lock()
	defer u.renderMu.Unlock()
	u.mu.Lock()
	u.rev++
	tree := u.buildTreeLocked()
	u.mu.Unlock()
	if session != nil {
		return session.Render(tree)
	}
	return nil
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

func (u *LiveUI) handleDynamicQueueEventLocked(event pluginapi.UIEvent) (shouldRender bool, previewNeeded bool) {
	if strings.HasPrefix(event.Node, "queue.select.") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(event.Node, "queue.select.")); err == nil {
			if idx >= 0 && idx < len(u.items) {
				if u.selectedIdx == idx {
					return false, false
				}
				u.selectedIdx = idx
				u.syncSelectedPreviewFromCacheLocked()
				return true, true
			}
		}
		return false, false
	}
	if strings.HasPrefix(event.Node, "queue.rm.") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(event.Node, "queue.rm.")); err == nil {
			changed := u.removeItemAtLocked(idx)
			return true, changed
		}
		return false, false
	}
	return false, false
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
		u.syncSelectedPreviewFromCacheLocked()
		return true
	}
	return false
}

func (u *LiveUI) removeItemAtLocked(idx int) bool {
	if idx < 0 || idx >= len(u.items) {
		return false
	}
	removed := u.items[idx]
	delete(u.previewCache, removed.Path)
	delete(u.estCache, removed.Path)
	u.items = append(u.items[:idx], u.items[idx+1:]...)
	if len(u.items) == 0 {
		u.selectedIdx = 0
		u.fullscreenOpen = false
		u.beforePreview = ""
		u.afterPreview = ""
		u.afterSummary = ""
		u.afterImgW = 0
		u.afterImgH = 0
		u.cancelPreviewLocked()
		return false
	}
	if u.selectedIdx >= len(u.items) {
		u.selectedIdx = len(u.items) - 1
	}
	u.syncSelectedPreviewFromCacheLocked()
	return true
}

func (u *LiveUI) addPathsLocked(paths []string) {
	seen := make(map[string]struct{}, len(u.items))
	for _, it := range u.items {
		seen[it.Path] = struct{}{}
	}
	for _, p := range paths {
		if _, exists := seen[p]; exists {
			continue
		}
		item, err := imgproc.ProbeFile(p)
		if err != nil {
			u.errorMsg = err.Error()
			continue
		}
		seen[p] = struct{}{}
		u.items = append(u.items, item)
		if u.outDir == "" {
			u.outDir = filepath.Join(filepath.Dir(p), "mtools-image-out")
		}
	}
	if u.selectedIdx >= len(u.items) {
		u.selectedIdx = max(0, len(u.items)-1)
	}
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
	baseH := max(220.0, sh-32-28-26-12-46)
	return clampFloat(baseW*z, 180, 1400), clampFloat(baseH*z, 180, 1400)
}

func orientedDimensions(item imgproc.ImageItem) (float64, float64) {
	w := float64(max(item.Width, 1))
	h := float64(max(item.Height, 1))
	if item.Meta.Orientation >= 5 && item.Meta.Orientation <= 8 {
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
	if img, ok := u.previewCache[item.Path]; ok && img != nil {
		b := img.Bounds()
		srcW = float64(max(b.Dx(), 1))
		srcH = float64(max(b.Dy(), 1))
	} else {
		srcW, srcH = orientedDimensions(item)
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
	if img, ok := u.previewCache[item.Path]; ok && img != nil {
		b := img.Bounds()
		srcW = float64(max(b.Dx(), 1))
		srcH = float64(max(b.Dy(), 1))
	} else {
		srcW, srcH = orientedDimensions(item)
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
	if asset, ok := u.beforeAssets[item.Path]; ok {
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
	c := item.Crop.Clamp()
	origW := max(item.Width, 1)
	origH := max(item.Height, 1)
	if item.Meta.Orientation >= 5 && item.Meta.Orientation <= 8 {
		origW, origH = origH, origW
	}
	if item.RotateDeg == 90 || item.RotateDeg == 270 {
		origW, origH = origH, origW
	}
	cutW := max(1, int(float64(origW)*c.W))
	cutH := max(1, int(float64(origH)*c.H))
	outW, outH := cutW, cutH
	switch u.resizeMode {
	case imgproc.ResizeFit:
		if rw > 0 && rh > 0 {
			fw, fh := fitToBox(float64(cutW), float64(cutH), float64(rw), float64(rh), 1.0)
			outW, outH = int(fw), int(fh)
		}
	case imgproc.ResizeExact:
		if rw > 0 && rh > 0 {
			outW, outH = rw, rh
		}
	case imgproc.ResizePercent:
		if rp > 0 {
			outW = max(1, int(float64(cutW)*rp/100))
			outH = max(1, int(float64(cutH)*rp/100))
		}
	}
	return outW, outH
}

func (u *LiveUI) scheduleThumbsLocked(session *pluginapi.UISession) {
	if session == nil || session.AssetsDir() == "" {
		return
	}
	for _, it := range u.items {
		if _, ok := u.thumbAssets[it.Path]; !ok {
			u.thumbPending = true
			break
		}
	}
	if !u.thumbPending || u.thumbWorkerRunning {
		return
	}
	u.thumbWorkerRunning = true
	go u.runThumbWorker(session)
}

func (u *LiveUI) runThumbWorker(session *pluginapi.UISession) {
	for {
		u.mu.Lock()
		u.thumbPending = false
		var pending []imgproc.ImageItem
		for _, it := range u.items {
			if _, ok := u.thumbAssets[it.Path]; !ok {
				pending = append(pending, it)
			}
		}
		if len(pending) == 0 {
			u.thumbWorkerRunning = false
			u.mu.Unlock()
			return
		}
		assetsDir := session.AssetsDir()
		u.mu.Unlock()

		updated := false
		for _, it := range pending {
			img, _, err := imgproc.DecodeImage(it.Path, 64, 64)
			if err != nil {
				continue
			}
			if it.Meta.Orientation > 1 {
				img = imgproc.ApplyOrientation(img, it.Meta.Orientation)
			}
			thumb := imaging.Fit(img, 48, 48, imaging.Linear)
			var buf bytes.Buffer
			if err := png.Encode(&buf, thumb); err != nil {
				continue
			}
			name := fmt.Sprintf("thumb_%s.png", pathHash(it.Path))
			if os.WriteFile(filepath.Join(assetsDir, name), buf.Bytes(), 0o644) == nil {
				u.mu.Lock()
				u.thumbAssets[it.Path] = name
				u.mu.Unlock()
				updated = true
			}
		}
		if updated {
			_ = u.renderSession(session)
		}
		u.mu.Lock()
		if !u.thumbPending {
			u.thumbWorkerRunning = false
			u.mu.Unlock()
			return
		}
		u.mu.Unlock()
	}
}

func (u *LiveUI) schedulePreviewLocked(delay time.Duration, session *pluginapi.UISession) {
	if session == nil || len(u.items) == 0 {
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
		if u.previewGen != gen || len(u.items) == 0 {
			u.mu.Unlock()
			return
		}
		u.triggerPreviewWorkerLocked(session)
		u.mu.Unlock()
	})
}

func (u *LiveUI) triggerPreviewWorkerLocked(session *pluginapi.UISession) {
	u.previewPending = true
	if u.previewWorkerRunning {
		return
	}
	u.previewWorkerRunning = true
	go u.runPreviewWorker(session)
}

type previewJobSnapshot struct {
	gen           uint64
	item          imgproc.ImageItem
	activeTab     string
	compressMode  string
	targetFormat  imgproc.ImageFormat
	quality       int
	maxSizePreset string
	autoDownscale bool
	resizeMode    imgproc.ResizeMode
	resizeW       int
	resizeH       int
	resizePct     float64
	outW          int
	outH          int
	bgMode        imgproc.BGRemoveMode
	bgTolerance   int
	bgFeather     int
	bgFill        string
	previewImg    image.Image
	estImg        image.Image
	beforeAsset   string
	assetsDir     string
}

func (u *LiveUI) runPreviewWorker(session *pluginapi.UISession) {
	for {
		u.mu.Lock()
		if !u.previewPending || len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) {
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
		ctx, cancel := context.WithCancel(context.Background())
		u.previewCancel = cancel

		snap := previewJobSnapshot{
			gen:           u.previewGen,
			item:          item,
			activeTab:     u.activeTab,
			compressMode:  u.compressMode,
			targetFormat:  u.resolvedTargetFormatLocked(item),
			quality:       u.quality,
			maxSizePreset: u.maxSizePreset,
			autoDownscale: u.autoDownscale,
			resizeMode:    u.resizeMode,
			resizeW:       rw,
			resizeH:       rh,
			resizePct:     rp,
			outW:          outW,
			outH:          outH,
			bgMode:        u.bgMode,
			bgTolerance:   u.bgTolerance,
			bgFeather:     u.bgFeather,
			bgFill:        u.bgFill,
			previewImg:    u.previewCache[item.Path],
			estImg:        u.estCache[item.Path],
			beforeAsset:   u.beforeAssets[item.Path],
			assetsDir:     session.AssetsDir(),
		}
		u.mu.Unlock()

		res := executePreviewJob(ctx, snap, u.t("tab.remove_bg"))
		wasCanceled := ctx.Err() != nil
		cancel()

		u.mu.Lock()
		if u.previewGen == snap.gen && !wasCanceled && u.selectedIdx >= 0 && u.selectedIdx < len(u.items) && u.items[u.selectedIdx].Path == snap.item.Path {
			if res.previewImg != nil {
				u.previewCache[snap.item.Path] = res.previewImg
			}
			if res.estImg != nil {
				u.estCache[snap.item.Path] = res.estImg
			}
			if res.beforeAsset != "" {
				u.beforeAssets[snap.item.Path] = res.beforeAsset
				u.beforePreview = res.beforeAsset
			}
			if res.reuseBeforeForAfter {
				u.afterPreview = u.beforePreview
			} else if res.afterBytes != nil && snap.assetsDir != "" {
				u.afterSlot = 1 - u.afterSlot
				nextName := fmt.Sprintf("after_slot_%d.png", u.afterSlot)
				if os.WriteFile(filepath.Join(snap.assetsDir, nextName), res.afterBytes, 0o644) == nil {
					if u.afterSlotFile != "" && u.afterSlotFile != nextName {
						_ = os.Remove(filepath.Join(snap.assetsDir, u.afterSlotFile))
					}
					u.afterSlotFile = nextName
					u.afterPreview = nextName
				}
			}
			if res.afterSummary != "" {
				u.afterSummary = res.afterSummary
			}
			if res.afterImgW > 0 && res.afterImgH > 0 {
				u.afterImgW = res.afterImgW
				u.afterImgH = res.afterImgH
			}
			u.recalcPreviewDisplayBoundsLocked()
		}
		morePending := u.previewPending
		if !morePending {
			u.previewWorkerRunning = false
		}
		u.mu.Unlock()

		_ = u.renderSession(session)

		if !morePending {
			return
		}
	}
}

type previewJobResult struct {
	previewImg          image.Image
	estImg              image.Image
	beforeAsset         string
	reuseBeforeForAfter bool
	afterBytes          []byte
	afterSummary        string
	afterImgW           float64
	afterImgH           float64
}

func executePreviewJob(ctx context.Context, snap previewJobSnapshot, removeBGLabel string) previewJobResult {
	var out previewJobResult
	if ctx.Err() != nil {
		return out
	}

	previewImg := snap.previewImg
	estImg := snap.estImg
	if previewImg == nil || (snap.activeTab == "compress" && estImg == nil) {
		decoded, _, err := imgproc.DecodeImage(snap.item.Path, previewBitmapMaxDim, previewBitmapMaxDim)
		if err != nil || ctx.Err() != nil {
			return out
		}
		if snap.item.Meta.Orientation > 1 {
			decoded = imgproc.ApplyOrientation(decoded, snap.item.Meta.Orientation)
		}
		b := decoded.Bounds()
		if max(b.Dx(), b.Dy()) > previewBitmapMaxDim {
			previewImg = imaging.Fit(decoded, previewBitmapMaxDim, previewBitmapMaxDim, imaging.Linear)
		} else {
			previewImg = decoded
		}
		if max(b.Dx(), b.Dy()) > estBitmapMaxDim {
			estImg = imaging.Fit(decoded, estBitmapMaxDim, estBitmapMaxDim, imaging.Box)
		} else {
			estImg = decoded
		}
		out.previewImg = previewImg
		out.estImg = estImg
	}

	if snap.beforeAsset == "" && snap.assetsDir != "" && previewImg != nil {
		var buf bytes.Buffer
		if png.Encode(&buf, previewImg) == nil {
			name := fmt.Sprintf("before_%s.png", pathHash(snap.item.Path))
			if os.WriteFile(filepath.Join(snap.assetsDir, name), buf.Bytes(), 0o644) == nil {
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
		if estImg == nil {
			estImg = previewImg
		}
		estBytes, exact := estimateCompressedSize(ctx, estImg, snap.item, snap.targetFormat, snap.quality, snap.maxSizePreset, snap.autoDownscale)
		if ctx.Err() != nil {
			return out
		}
		if estBytes > 0 {
			prefix := "~"
			if !exact {
				prefix = "~"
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
		if snap.resizeMode == imgproc.ResizeExact && snap.resizeW > 0 && snap.resizeH > 0 {
			aw, ah := fitToBox(float64(snap.resizeW), float64(snap.resizeH), previewBitmapMaxDim, previewBitmapMaxDim, 1.0)
			afterImg = imaging.Resize(afterImg, max(1, int(aw)), max(1, int(ah)), imaging.Linear)
		}
		var buf bytes.Buffer
		if png.Encode(&buf, afterImg) == nil {
			out.afterBytes = buf.Bytes()
			out.afterImgW = float64(max(snap.outW, 1))
			out.afterImgH = float64(max(snap.outH, 1))
		}
		out.afterSummary = fmt.Sprintf("%dx%d px", snap.outW, snap.outH)

	case "remove_bg":
		if previewImg == nil {
			return out
		}
		spec := imgproc.BGRemoveSpec{
			Mode:      snap.bgMode,
			Tolerance: snap.bgTolerance,
			Feather:   snap.bgFeather,
			KeyR:      255,
			KeyG:      255,
			KeyB:      255,
			BgFill:    snap.bgFill,
		}
		afterImg := previewImg
		if fg, err := imgproc.RemoveBackgroundPureGo(ctx, previewImg, spec); err == nil {
			afterImg = imgproc.CompositeBackground(fg, snap.bgFill)
		}
		if ctx.Err() != nil {
			return out
		}
		var buf bytes.Buffer
		if png.Encode(&buf, afterImg) == nil {
			out.afterBytes = buf.Bytes()
			ab := afterImg.Bounds()
			out.afterImgW = float64(max(ab.Dx(), 1))
			out.afterImgH = float64(max(ab.Dy(), 1))
		}
		out.afterSummary = fmt.Sprintf("%s • %s", strings.ToUpper(snap.bgFill), removeBGLabel)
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

	if maxBytes > 0 {
		scaledMax := max(1024, int64(float64(maxBytes)/scaleFactor))
		if b, err := imgproc.EncodeWithinTargetBytes(ctx, estImg, targetFmt, quality, scaledMax, autoDownscale); err == nil {
			est := int64(float64(len(b)) * scaleFactor)
			if est > maxBytes {
				est = maxBytes
			}
			return est, exact
		}
	}

	var encBuf bytes.Buffer
	if err := imgproc.EncodeImage(&encBuf, estImg, targetFmt, quality); err != nil {
		return 0, false
	}
	return int64(float64(encBuf.Len()) * scaleFactor), exact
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

func (u *LiveUI) applyAspectToSelectedLocked(rw, rh float64) {
	if len(u.items) == 0 || u.selectedIdx < 0 || u.selectedIdx >= len(u.items) || u.beforeW <= 0 || u.beforeH <= 0 {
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

func (u *LiveUI) buildBatchSpecLocked() imgproc.BatchSpec {
	itemsCopy := make([]imgproc.ImageItem, len(u.items))
	copy(itemsCopy, u.items)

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

	rw, _ := strconv.Atoi(u.resizeW)
	rh, _ := strconv.Atoi(u.resizeH)
	rp, _ := strconv.ParseFloat(u.resizePct, 64)

	outDir := u.outDir
	if outDir == "" && len(itemsCopy) > 0 {
		outDir = filepath.Join(filepath.Dir(itemsCopy[0].Path), "mtools-image-out")
	}

	targetFmt := u.targetFormat
	if u.compressMode == "compress_only" {
		targetFmt = imgproc.FormatOriginal
	}

	return imgproc.BatchSpec{
		Mode:           u.activeTab,
		Items:          itemsCopy,
		TargetFormat:   targetFmt,
		Quality:        u.quality,
		TargetMaxBytes: maxBytes,
		AutoDownscale:  u.autoDownscale,
		SkipIfLarger:   u.skipIfLarger,
		Resize: imgproc.ResizeSpec{
			Mode:       u.resizeMode,
			Width:      rw,
			Height:     rh,
			Percent:    rp,
			KeepAspect: true,
		},
		BGRemove: imgproc.BGRemoveSpec{
			Mode:        u.bgMode,
			Tolerance:   u.bgTolerance,
			Feather:     u.bgFeather,
			KeyR:        255,
			KeyG:        255,
			KeyB:        255,
			BgFill:      u.bgFill,
			ModelPath:   u.customModelPath,
			RuntimePath: u.customRTPath,
		},
		StripMetadata: u.activeTab == "strip_exif",
		AutoOrient:    u.autoOrient,
		PreserveICC:   u.preserveICC,
		LosslessStrip: u.losslessStrip,
		Overwrite:     u.overwrite && u.activeTab == "strip_exif",
		OutDir:        outDir,
		Suffix:        u.suffix,
	}
}

func (u *LiveUI) runDownloadAIModel(session *pluginapi.UISession) {
	targetRoot := ""
	if session != nil {
		targetRoot = session.SharedToolsDir()
	}
	if targetRoot == "" {
		targetRoot = u.dataDir
	}
	modelPath, err := imgproc.FetchAIModelAndRuntime(context.Background(), targetRoot, imgproc.ModelFetcherConfig{}, func(done, total float64, stage string) {
		u.mu.Lock()
		u.progressDone = int(done)
		u.progressTotal = max(int(total), 1)
		u.progressMsg = stage
		u.mu.Unlock()
		_ = u.renderSession(session)
	})

	u.mu.Lock()
	u.downloadingAI = false
	if err != nil {
		u.errorMsg = err.Error()
		u.progressMsg = ""
	} else {
		u.customModelPath = modelPath
		u.statusMsg = u.t("bg.ai_ready")
		u.progressMsg = ""
	}
	u.mu.Unlock()
	_ = u.renderSession(session)
}

func (u *LiveUI) runBatchJob(ctx context.Context, spec imgproc.BatchSpec, session *pluginapi.UISession) {
	j := imgproc.ImageJob{Spec: spec}
	res, err := j.Run(ctx, func(p job.Progress) {
		u.mu.Lock()
		u.progressDone = int(p.Done)
		u.progressTotal = int(p.Total)
		u.progressMsg = p.Message
		u.mu.Unlock()
		_ = u.renderSession(session)
	})

	u.mu.Lock()
	u.running = false
	u.cancelJob = nil
	needReload := false
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, job.ErrCanceled) {
			u.statusMsg = "Canceled"
		} else {
			u.errorMsg = err.Error()
		}
	} else {
		u.statusMsg = res.Summary
		if len(res.Outputs) > 0 {
			u.lastOutPath = res.Outputs[0]
		}
		if u.history != nil {
			_ = u.history.Add(imgproc.HistoryItem{
				ID:          fmt.Sprintf("img-%d", time.Now().UnixNano()),
				Operation:   spec.Mode,
				Summary:     res.Summary,
				OutputDir:   spec.OutDir,
				FileCount:   len(spec.Items),
				CompletedAt: time.Now(),
			})
		}
		if spec.Overwrite {
			clear(u.previewCache)
			clear(u.estCache)
			for i := range u.items {
				delete(u.beforeAssets, u.items[i].Path)
				if probed, perr := imgproc.ProbeFile(u.items[i].Path); perr == nil {
					u.items[i] = probed
				}
			}
			u.syncSelectedPreviewFromCacheLocked()
			needReload = true
		}
	}
	if needReload && len(u.items) > 0 {
		u.schedulePreviewLocked(0, session)
	}
	u.mu.Unlock()
	_ = u.renderSession(session)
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
