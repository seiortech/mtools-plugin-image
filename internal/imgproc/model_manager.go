package imgproc

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/amikos-tech/pure-onnx/ort"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	DefaultU2NetModelURL       = "https://huggingface.co/tomjackson2023/rembg/resolve/main/u2netp.onnx"
	FallbackU2NetModelURL      = "https://github.com/danielgatis/rembg/releases/download/v0.0.0/u2netp.onnx"
	DefaultLaMaModelURL        = "https://huggingface.co/Carve/LaMa-ONNX/resolve/main/lama_fp32.onnx"
	FallbackLaMaModelURL       = "https://huggingface.co/imagingforgood/lama-512-onnx/resolve/main/lama_512.onnx"
	DefaultMIGANModelURL       = "https://huggingface.co/andraniksargsyan/migan/resolve/main/migan.onnx"
	FallbackMIGANModelURL      = "https://huggingface.co/imagingforgood/mi-gan-512-onnx/resolve/main/migan.onnx"
	DefaultU2NetModelSHA256    = "" // Optional pinned digest; verified when non-empty.
	DefaultONNXRuntimeVersion  = "1.23.2"
	DefaultONNXRuntimeNuGetURL = "https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime/1.23.2/microsoft.ml.onnxruntime.1.23.2.nupkg"

	MaxModelDownloadBytes        = 64 << 20
	MaxInpaintModelDownloadBytes = 256 << 20
	MaxRuntimeExtractBytes       = 128 << 20
	MaxRuntimeArchiveBytes       = 256 << 20
	maxZipCentralDirBytes        = 4 << 20
	zipEOCDTailBytes             = 65536
)

// ModelFetcherConfig allows callers and tests to override URLs, expected digests,
// target platform, or inject a custom HTTPClient.
type ModelFetcherConfig struct {
	ModelURL              string
	ExpectedSHA256        string
	RuntimeNuGetURL       string
	ExpectedRuntimeSHA256 string
	SkipORT               bool
	HTTPClient            *http.Client
	GOOS                  string
	GOARCH                string
}

type onnxRuntimeSpec struct {
	primaryEntry   string
	companionEntry string
	primaryName    string
	companionName  string
	mode           os.FileMode
	expectedMagic  string // "macho", "elf", "pe"
}

// PlatformONNXRuntimeLibraryName returns the native ONNX Runtime shared library
// filename for the current OS/architecture.
func PlatformONNXRuntimeLibraryName() (string, error) {
	spec, err := platformONNXRuntimeSpec(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	return spec.primaryName, nil
}

func platformONNXRuntimeSpec(goos, goarch string) (onnxRuntimeSpec, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	switch goos {
	case "darwin":
		switch goarch {
		case "arm64":
			return onnxRuntimeSpec{
				primaryEntry:  "runtimes/osx-arm64/native/libonnxruntime.dylib",
				primaryName:   "libonnxruntime.dylib",
				mode:          0o755,
				expectedMagic: "macho",
			}, nil
		case "amd64":
			return onnxRuntimeSpec{
				primaryEntry:  "runtimes/osx-x64/native/libonnxruntime.dylib",
				primaryName:   "libonnxruntime.dylib",
				mode:          0o755,
				expectedMagic: "macho",
			}, nil
		}
	case "linux":
		switch goarch {
		case "arm64":
			return onnxRuntimeSpec{
				primaryEntry:   "runtimes/linux-arm64/native/libonnxruntime.so",
				companionEntry: "runtimes/linux-arm64/native/libonnxruntime_providers_shared.so",
				primaryName:    "libonnxruntime.so",
				companionName:  "libonnxruntime_providers_shared.so",
				mode:           0o755,
				expectedMagic:  "elf",
			}, nil
		case "amd64":
			return onnxRuntimeSpec{
				primaryEntry:   "runtimes/linux-x64/native/libonnxruntime.so",
				companionEntry: "runtimes/linux-x64/native/libonnxruntime_providers_shared.so",
				primaryName:    "libonnxruntime.so",
				companionName:  "libonnxruntime_providers_shared.so",
				mode:           0o755,
				expectedMagic:  "elf",
			}, nil
		}
	case "windows":
		switch goarch {
		case "arm64":
			return onnxRuntimeSpec{
				primaryEntry:   "runtimes/win-arm64/native/onnxruntime.dll",
				companionEntry: "runtimes/win-arm64/native/onnxruntime_providers_shared.dll",
				primaryName:    "onnxruntime.dll",
				companionName:  "onnxruntime_providers_shared.dll",
				mode:           0o644,
				expectedMagic:  "pe",
			}, nil
		case "amd64":
			return onnxRuntimeSpec{
				primaryEntry:   "runtimes/win-x64/native/onnxruntime.dll",
				companionEntry: "runtimes/win-x64/native/onnxruntime_providers_shared.dll",
				primaryName:    "onnxruntime.dll",
				companionName:  "onnxruntime_providers_shared.dll",
				mode:           0o644,
				expectedMagic:  "pe",
			}, nil
		}
	}
	return onnxRuntimeSpec{}, fmt.Errorf("%w: unsupported platform %s/%s", ErrUnsupportedFormat, goos, goarch)
}

func validSharedLibHeader(hdr []byte, kind string) bool {
	switch kind {
	case "macho":
		if len(hdr) < 4 {
			return false
		}
		return bytes.Equal(hdr[:4], []byte{0xCF, 0xFA, 0xED, 0xFE}) || // MH_MAGIC_64 LE
			bytes.Equal(hdr[:4], []byte{0xCE, 0xFA, 0xED, 0xFE}) || // MH_MAGIC LE
			bytes.Equal(hdr[:4], []byte{0xFE, 0xED, 0xFA, 0xCF}) || // MH_MAGIC_64 BE
			bytes.Equal(hdr[:4], []byte{0xCA, 0xFE, 0xBA, 0xBE}) || // FAT_MAGIC
			bytes.Equal(hdr[:4], []byte{0xBE, 0xBA, 0xFE, 0xCA}) // FAT_CIGAM
	case "elf":
		return len(hdr) >= 4 && bytes.Equal(hdr[:4], []byte{0x7F, 'E', 'L', 'F'})
	case "pe":
		return len(hdr) >= 2 && hdr[0] == 'M' && hdr[1] == 'Z'
	default:
		return len(hdr) > 0
	}
}

// ResolveAIModelPaths locates the U2-Net ONNX model and ONNX Runtime shared library.
// It checks explicit overrides first, then the host's shared tools directory
// (<shared_tools_dir>/models and <shared_tools_dir>), then <dataDir>/models and <dataDir>.
func ResolveAIModelPaths(dataDir, customModel, customRuntime string) (modelPath string, runtimePath string, err error) {
	return ResolveAIModelPathsIn("", dataDir, customModel, customRuntime)
}

// ResolveAIModelComponentsIn independently resolves whichever of the U2-Net model and
// ONNX Runtime library are currently installed, returning empty strings for missing pieces.
func ResolveAIModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime string) (modelPath string, runtimePath string) {
	sharedDir := strings.TrimSpace(sharedToolsDir)
	if sharedDir == "" {
		sharedDir = pluginapi.NewSharedTools(nil).SharedToolsDir()
	}
	searchRoots := make([]string, 0, 2)
	if sharedDir != "" {
		sharedDir = filepath.Clean(sharedDir)
		searchRoots = append(searchRoots, sharedDir)
	}
	if dataDir != "" {
		cleanData := filepath.Clean(dataDir)
		if cleanData != sharedDir {
			searchRoots = append(searchRoots, cleanData)
		}
	}

	customModel = ExpandHomePath(strings.TrimSpace(customModel))
	if customModel != "" {
		if isRegularNonEmptyFile(customModel) {
			modelPath = customModel
		}
	}
	if modelPath == "" {
		for _, root := range searchRoots {
			for _, cand := range []string{
				filepath.Join(root, "models", "u2netp.onnx"),
				filepath.Join(root, "u2netp.onnx"),
			} {
				if isRegularNonEmptyFile(cand) {
					modelPath = cand
					break
				}
			}
			if modelPath != "" {
				break
			}
		}
	}

	customRuntime = ExpandHomePath(strings.TrimSpace(customRuntime))
	if customRuntime != "" {
		if isRegularNonEmptyFile(customRuntime) {
			runtimePath = customRuntime
		}
	}
	if runtimePath == "" {
		primaryName, _ := PlatformONNXRuntimeLibraryName()
		for _, root := range searchRoots {
			if primaryName != "" {
				for _, cand := range []string{
					filepath.Join(root, "models", primaryName),
					filepath.Join(root, primaryName),
				} {
					if isRegularNonEmptyFile(cand) {
						runtimePath = cand
						break
					}
				}
			}
			if runtimePath != "" {
				break
			}
			for _, cacheDir := range []string{
				filepath.Join(root, "models"),
				root,
			} {
				if libPath, err := ort.EnsureOnnxRuntimeSharedLibrary(
					ort.WithBootstrapCacheDir(cacheDir),
					ort.WithBootstrapDisableDownload(true),
				); err == nil && libPath != "" {
					runtimePath = libPath
					break
				}
			}
			if runtimePath != "" {
				break
			}
		}
	}
	return modelPath, runtimePath
}

func resolveSearchRoots(sharedToolsDir, dataDir string) []string {
	sharedDir := strings.TrimSpace(sharedToolsDir)
	if sharedDir == "" {
		sharedDir = pluginapi.NewSharedTools(nil).SharedToolsDir()
	}
	searchRoots := make([]string, 0, 2)
	if sharedDir != "" {
		sharedDir = filepath.Clean(sharedDir)
		searchRoots = append(searchRoots, sharedDir)
	}
	if dataDir != "" {
		cleanData := filepath.Clean(dataDir)
		if cleanData != sharedDir {
			searchRoots = append(searchRoots, cleanData)
		}
	}
	return searchRoots
}

func resolveONNXRuntimeIn(searchRoots []string, customRuntime string) string {
	customRuntime = ExpandHomePath(strings.TrimSpace(customRuntime))
	if customRuntime != "" && isRegularNonEmptyFile(customRuntime) {
		return customRuntime
	}
	primaryName, _ := PlatformONNXRuntimeLibraryName()
	for _, root := range searchRoots {
		if primaryName != "" {
			for _, cand := range []string{
				filepath.Join(root, "models", primaryName),
				filepath.Join(root, primaryName),
			} {
				if isRegularNonEmptyFile(cand) {
					return cand
				}
			}
		}
		for _, cacheDir := range []string{
			filepath.Join(root, "models"),
			root,
		} {
			if libPath, err := ort.EnsureOnnxRuntimeSharedLibrary(
				ort.WithBootstrapCacheDir(cacheDir),
				ort.WithBootstrapDisableDownload(true),
			); err == nil && libPath != "" {
				return libPath
			}
		}
	}
	return ""
}

// ResolveInpaintModelComponentsIn independently resolves whichever of the inpainting
// ONNX model (lama_fp32.onnx / migan.onnx) and ONNX Runtime library are installed.
func ResolveInpaintModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime string) (modelPath string, runtimePath string) {
	searchRoots := resolveSearchRoots(sharedToolsDir, dataDir)
	customModel = ExpandHomePath(strings.TrimSpace(customModel))
	if customModel != "" && isRegularNonEmptyFile(customModel) {
		modelPath = customModel
	}
	if modelPath == "" {
		names := []string{"lama_fp32.onnx", "migan.onnx", "lama_512.onnx"}
		for _, root := range searchRoots {
			for _, name := range names {
				for _, cand := range []string{
					filepath.Join(root, "models", name),
					filepath.Join(root, name),
				} {
					if isRegularNonEmptyFile(cand) {
						modelPath = cand
						break
					}
				}
				if modelPath != "" {
					break
				}
			}
			if modelPath != "" {
				break
			}
		}
	}
	runtimePath = resolveONNXRuntimeIn(searchRoots, customRuntime)
	return modelPath, runtimePath
}

// ResolveInpaintModelPathsIn resolves both the inpainting ONNX model and ONNX Runtime path.
func ResolveInpaintModelPathsIn(sharedToolsDir, dataDir, customModel, customRuntime string) (modelPath string, runtimePath string, err error) {
	modelPath, runtimePath = ResolveInpaintModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime)
	if modelPath == "" || runtimePath == "" {
		return modelPath, runtimePath, ErrMissingInpaintModel
	}
	return modelPath, runtimePath, nil
}

// ResolveAIModelPathsIn resolves AI model and ONNX Runtime paths using an explicit sharedToolsDir
// before falling back to pluginapi.NewSharedTools(nil).SharedToolsDir() and dataDir.
func ResolveAIModelPathsIn(sharedToolsDir, dataDir, customModel, customRuntime string) (modelPath string, runtimePath string, err error) {
	modelPath, runtimePath = ResolveAIModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime)
	if modelPath == "" || runtimePath == "" {
		return modelPath, runtimePath, ErrMissingAIModel
	}
	return modelPath, runtimePath, nil
}

func isRegularNonEmptyFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Size() > 0
}

func validateDownloadURL(rawURL string, requireHTTPS bool) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%w: invalid download URL", ErrDownloadFailed)
	}
	if requireHTTPS && !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("%w: download URL must use https", ErrDownloadFailed)
	}
	return nil
}

// InstalledAIModelInfo describes an installed ONNX model or runtime library on disk.
type InstalledAIModelInfo struct {
	Kind      string // "u2net", "migan", "lama", "ort"
	Name      string
	Path      string
	SizeBytes int64
}

// ListInstalledAIModels returns all discovered segmentation, inpainting, and ORT files.
func ListInstalledAIModels(sharedToolsDir, dataDir, customSeg, customInpaint, customRT string) []InstalledAIModelInfo {
	roots := resolveSearchRoots(sharedToolsDir, dataDir)
	seen := make(map[string]struct{})
	var out []InstalledAIModelInfo
	add := func(kind, p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 {
			return
		}
		key := CaseFoldPath(p)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, InstalledAIModelInfo{
			Kind:      kind,
			Name:      filepath.Base(p),
			Path:      p,
			SizeBytes: st.Size(),
		})
	}

	if customSeg != "" {
		add("u2net", customSeg)
	}
	if customInpaint != "" {
		add("inpaint", customInpaint)
	}
	if customRT != "" {
		add("ort", customRT)
	}
	for _, root := range roots {
		for _, sub := range []string{"models", ""} {
			dir := root
			if sub != "" {
				dir = filepath.Join(root, sub)
			}
			add("u2net", filepath.Join(dir, "u2netp.onnx"))
			add("u2net", filepath.Join(dir, "isnet-general-use.onnx"))
			add("migan", filepath.Join(dir, "migan.onnx"))
			add("lama", filepath.Join(dir, "lama_fp32.onnx"))
			add("lama", filepath.Join(dir, "lama_512.onnx"))
			if spec, err := platformONNXRuntimeSpec(runtime.GOOS, runtime.GOARCH); err == nil {
				add("ort", filepath.Join(dir, spec.primaryName))
			}
		}
		add("sdcpp", filepath.Join(root, "models", "sdcpp", sdcliBinaryName()))
		add("sdcpp", filepath.Join(root, "sdcpp", sdcliBinaryName()))
		add("sdcpp", filepath.Join(root, sdcliBinaryName()))
		promptDir := filepath.Join(root, "models", "prompt")
		if entries, err := os.ReadDir(promptDir); err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				subDir := filepath.Join(promptDir, ent.Name())
				if files, ferr := os.ReadDir(subDir); ferr == nil {
					for _, f := range files {
						if !f.IsDir() && !strings.HasSuffix(f.Name(), ".tmp") {
							add("prompt", filepath.Join(subDir, f.Name()))
						}
					}
				}
			}
		}
	}
	return out
}

// DeleteAIModelFile unloads active ONNX sessions (unlocking DLLs on Windows) and removes path.
func DeleteAIModelFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return ErrInvalidOutputDir
	}
	CloseAISession()
	return os.Remove(path)
}

func resolveInpaintPresetFile(sharedToolsDir, dataDir, customModel string, preset InpaintModelPreset) string {
	if customModel = strings.TrimSpace(customModel); customModel != "" && isRegularNonEmptyFile(customModel) {
		return customModel
	}
	fileName := "lama_fp32.onnx"
	if preset == InpaintPresetMIGAN {
		fileName = "migan.onnx"
	}
	for _, root := range resolveSearchRoots(sharedToolsDir, dataDir) {
		for _, cand := range []string{
			filepath.Join(root, "models", fileName),
			filepath.Join(root, fileName),
		} {
			if isRegularNonEmptyFile(cand) {
				return cand
			}
		}
	}
	return ""
}
