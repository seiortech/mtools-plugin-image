package imgproc

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	DefaultSDCPPVersion  = "master-435-9333c9e"
	MaxSDCLIArchiveBytes = 256 << 20
	MaxSDModelFileBytes  = 16 << 30 // 16 GiB safety cap per file
)

type sdcliDownloadSpec struct {
	URL           string
	BinaryName    string
	ExpectedMagic string
}

func platformSDCLISpec(goos, goarch string) (sdcliDownloadSpec, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	base := "https://github.com/leejet/stable-diffusion.cpp/releases/download/" + DefaultSDCPPVersion
	switch goos {
	case "windows":
		if goarch == "amd64" {
			return sdcliDownloadSpec{
				URL:           base + "/sd-" + DefaultSDCPPVersion + "-bin-win-avx2-x64.zip",
				BinaryName:    "sd-cli.exe",
				ExpectedMagic: "pe",
			}, nil
		}
	case "darwin":
		if goarch == "arm64" {
			return sdcliDownloadSpec{
				URL:           base + "/sd-" + DefaultSDCPPVersion + "-bin-Darwin-macOS-14.7.4-arm64.zip",
				BinaryName:    "sd-cli",
				ExpectedMagic: "macho",
			}, nil
		}
	case "linux":
		if goarch == "amd64" {
			return sdcliDownloadSpec{
				URL:           base + "/sd-" + DefaultSDCPPVersion + "-bin-Linux-Ubuntu-24.04-x86_64.zip",
				BinaryName:    "sd-cli",
				ExpectedMagic: "elf",
			}, nil
		}
	}
	return sdcliDownloadSpec{}, fmt.Errorf("%w: no prebuilt sd-cli for %s/%s; locate a local binary manually", ErrUnsupportedFormat, goos, goarch)
}

func sdcliBinaryName() string {
	if runtime.GOOS == "windows" {
		return "sd-cli.exe"
	}
	return "sd-cli"
}

// ResolveSDCLIEngine locates sd-cli in override, shared_tools_dir, dataDir, or OS PATH/package managers.
func ResolveSDCLIEngine(sharedToolsDir, dataDir, customSDPath string) string {
	cands := DiscoverSDCLI(context.Background(), sharedToolsDir, dataDir, customSDPath, false)
	if len(cands) > 0 {
		return cands[0].Path
	}
	return ""
}

// DiscoverSDCLI discovers sd-cli/sd installations across configured path, shared tools, plugin data, and OS package managers.
func DiscoverSDCLI(ctx context.Context, sharedToolsDir, dataDir, customSDPath string, probeVersion bool) []bindiscover.Candidate {
	return DiscoverSDCLIWith(ctx, nil, sharedToolsDir, dataDir, customSDPath, probeVersion)
}

// DiscoverSDCLIWith runs sd-cli discovery using the supplied Discoverer.
func DiscoverSDCLIWith(ctx context.Context, d bindiscover.Discoverer, sharedToolsDir, dataDir, customSDPath string, probeVersion bool) []bindiscover.Candidate {
	if d == nil {
		d = bindiscover.Default()
	}
	var extraDirs []string
	for _, root := range resolveSearchRoots(sharedToolsDir, dataDir) {
		extraDirs = append(extraDirs,
			filepath.Join(root, "models", "sdcpp"),
			filepath.Join(root, "sdcpp"),
			filepath.Join(root, "bin"),
			root,
		)
	}
	return d.Discover(ctx, bindiscover.Spec{
		Names:          []string{"sd-cli", "sd"},
		ConfiguredPath: ExpandHomePath(strings.TrimSpace(customSDPath)),
		SharedToolsDir: strings.TrimSpace(sharedToolsDir),
		PluginDataDir:  strings.TrimSpace(dataDir),
		ExtraDirs:      extraDirs,
		VersionArgs:    []string{"--version"},
		ProbeVersion:   probeVersion,
	})
}

// LocalResolvedFiles holds resolved local weight files for a profile.
type LocalResolvedFiles struct {
	ModelPath string
	VAEPath   string
	ClipLPath string
	T5XXLPath string
	IsFlux    bool
}

type localModelDownloadFile struct {
	Name string
	URL  string
}

func localPresetDownloadFiles(presetID string) ([]localModelDownloadFile, bool) {
	switch presetID {
	case LocalPresetSD15Inpaint:
		return []localModelDownloadFile{
			{
				Name: "sd-v1-5-inpainting.safetensors",
				URL:  "https://huggingface.co/runwayml/stable-diffusion-inpainting/resolve/main/sd-v1-5-inpainting.safetensors",
			},
		}, false
	case LocalPresetFluxKontext:
		return []localModelDownloadFile{
			{
				Name: "flux1-kontext-dev-Q4_K_M.gguf",
				URL:  "https://huggingface.co/bullerwins/FLUX.1-Kontext-dev-GGUF/resolve/main/flux1-kontext-dev-Q4_K_M.gguf",
			},
			{
				Name: "ae.safetensors",
				URL:  "https://huggingface.co/black-forest-labs/FLUX.1-schnell/resolve/main/ae.safetensors",
			},
			{
				Name: "clip_l.safetensors",
				URL:  "https://huggingface.co/comfyanonymous/flux_text_encoders/resolve/main/clip_l.safetensors",
			},
			{
				Name: "t5xxl_fp8_e4m3fn.safetensors",
				URL:  "https://huggingface.co/comfyanonymous/flux_text_encoders/resolve/main/t5xxl_fp8_e4m3fn.safetensors",
			},
		}, true
	default:
		return nil, false
	}
}

// ResolveLocalPromptModelFiles checks whether all required local weights exist on disk.
func ResolveLocalPromptModelFiles(sharedToolsDir, dataDir string, p AIModelProfile) (LocalResolvedFiles, bool) {
	if !p.BuiltIn || p.LocalPresetID == "" {
		mp := strings.TrimSpace(p.ModelPath)
		if !isRegularNonEmptyFile(mp) {
			return LocalResolvedFiles{}, false
		}
		res := LocalResolvedFiles{
			ModelPath: mp,
			VAEPath:   strings.TrimSpace(p.VAEPath),
			ClipLPath: strings.TrimSpace(p.ClipLPath),
			T5XXLPath: strings.TrimSpace(p.T5XXLPath),
		}
		res.IsFlux = res.VAEPath != "" && res.ClipLPath != "" && res.T5XXLPath != ""
		return res, true
	}

	files, isFlux := localPresetDownloadFiles(p.LocalPresetID)
	if len(files) == 0 {
		return LocalResolvedFiles{}, false
	}
	for _, root := range resolveSearchRoots(sharedToolsDir, dataDir) {
		dir := filepath.Join(root, "models", "prompt", p.LocalPresetID)
		allFound := true
		resolved := make([]string, len(files))
		for i, f := range files {
			cand := filepath.Join(dir, f.Name)
			if !isRegularNonEmptyFile(cand) {
				allFound = false
				break
			}
			resolved[i] = cand
		}
		if allFound {
			out := LocalResolvedFiles{ModelPath: resolved[0], IsFlux: isFlux}
			if isFlux && len(resolved) >= 4 {
				out.VAEPath = resolved[1]
				out.ClipLPath = resolved[2]
				out.T5XXLPath = resolved[3]
			}
			return out, true
		}
	}
	return LocalResolvedFiles{}, false
}

// FetchSDCLIEngine downloads and verifies the platform sd-cli binary into <targetDir>/sdcpp/.
func FetchSDCLIEngine(ctx context.Context, targetDir string, cfg ModelFetcherConfig, progress func(done, total float64, msg string)) (string, error) {
	log := pluginapi.LoggerFromContext(ctx).With("component", "sdcpp")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	log.Info("fetching sd-cli engine")
	spec, err := platformSDCLISpec(cfg.GOOS, cfg.GOARCH)
	if err != nil {
		return "", err
	}
	dlURL := spec.URL
	if strings.TrimSpace(cfg.ModelURL) != "" {
		dlURL = cfg.ModelURL
	}
	u, err := url.Parse(dlURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("%w: sd-cli download requires HTTPS", ErrDownloadFailed)
	}

	sdDir := filepath.Join(targetDir, "sdcpp")
	if err := os.MkdirAll(sdDir, 0o755); err != nil {
		return "", err
	}

	tmpZip, err := os.CreateTemp(sdDir, "sdcpp-*.zip")
	if err != nil {
		return "", err
	}
	tmpZipPath := tmpZip.Name()
	defer func() {
		_ = tmpZip.Close()
		_ = os.Remove(tmpZipPath)
	}()

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Error("sd-cli download failed", "err", pluginapi.RedactString(err.Error()))
		return "", fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(err.Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
	}

	if err := streamToFileBounded(ctx, resp.Body, tmpZip, resp.ContentLength, MaxSDCLIArchiveBytes, "Downloading sd-cli engine...", progress); err != nil {
		return "", err
	}
	if err := tmpZip.Close(); err != nil {
		return "", err
	}

	zr, err := zip.OpenReader(tmpZipPath)
	if err != nil {
		return "", fmt.Errorf("%w: invalid sd-cli archive: %v", ErrDownloadFailed, err)
	}
	defer zr.Close()

	var targetFile *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || (f.Mode()&os.ModeSymlink) != 0 {
			continue
		}
		clean := filepath.ToSlash(filepath.Clean(f.Name))
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		if strings.EqualFold(filepath.Base(clean), spec.BinaryName) || strings.EqualFold(filepath.Base(clean), "sd") || strings.EqualFold(filepath.Base(clean), "sd.exe") {
			targetFile = f
			break
		}
	}
	if targetFile == nil {
		return "", fmt.Errorf("%w: archive missing %s", ErrDownloadFailed, spec.BinaryName)
	}

	rc, err := targetFile.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	finalPath := filepath.Join(sdDir, spec.BinaryName)
	tmpBin, err := os.CreateTemp(sdDir, "sd-cli-*.tmp")
	if err != nil {
		return "", err
	}
	tmpBinPath := tmpBin.Name()
	cleanupBin := true
	defer func() {
		_ = tmpBin.Close()
		if cleanupBin {
			_ = os.Remove(tmpBinPath)
		}
	}()

	var hdr [8]byte
	hdrN, _ := io.ReadFull(rc, hdr[:])
	if !validSharedLibHeader(hdr[:hdrN], spec.ExpectedMagic) {
		return "", fmt.Errorf("%w: invalid %s executable header", ErrUnsupportedFormat, spec.ExpectedMagic)
	}
	if _, err := tmpBin.Write(hdr[:hdrN]); err != nil {
		return "", err
	}
	if err := streamToFileBounded(ctx, rc, tmpBin, int64(targetFile.UncompressedSize64)-int64(hdrN), MaxSDCLIArchiveBytes, "Extracting sd-cli...", nil); err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		_ = tmpBin.Chmod(0o755)
	}
	if err := tmpBin.Sync(); err != nil {
		return "", err
	}
	if err := tmpBin.Close(); err != nil {
		return "", err
	}
	if err := replaceFileAtomic(tmpBinPath, finalPath); err != nil {
		return "", err
	}
	cleanupBin = false
	if progress != nil {
		progress(100, 100, "sd-cli ready")
	}
	return finalPath, nil
}

// FetchLocalPromptModel downloads the required model weights for a local preset after checking free disk space.
func FetchLocalPromptModel(ctx context.Context, targetRoot string, p AIModelProfile, cfg ModelFetcherConfig, progress func(done, total float64, msg string)) error {
	log := pluginapi.LoggerFromContext(ctx).With("component", "sdcpp")
	if err := ctx.Err(); err != nil {
		return err
	}
	log.Info("fetching local prompt model", "preset", p.LocalPresetID)
	files, _ := localPresetDownloadFiles(p.LocalPresetID)
	if len(files) == 0 {
		return ErrMissingLocalModel
	}
	destDir := filepath.Join(targetRoot, "models", "prompt", p.LocalPresetID)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}

	// Preflight free disk space guard
	reqs := p.EffectiveLocalRequirements()
	hw := ProbeSystemHardware(destDir)
	report := EvaluateLocalPreflight(reqs, hw, true)
	if report.DiskBlockedForDownload {
		return fmt.Errorf("%w: need %.1f GB more free disk space", ErrInsufficientDiskSpace, report.MissingDiskGB)
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 0} // bounded by ctx & Read loops
	}

	for idx, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		destPath := filepath.Join(destDir, f.Name)
		if isRegularNonEmptyFile(destPath) {
			continue
		}
		u, err := url.Parse(f.URL)
		if err != nil || !strings.EqualFold(u.Scheme, "https") {
			return fmt.Errorf("%w: model download requires HTTPS", ErrDownloadFailed)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			log.Error("local prompt model download failed", "file", f.Name, "err", pluginapi.RedactString(err.Error()))
			return fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(err.Error()))
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			return fmt.Errorf("%w: HTTP %d for %s", ErrDownloadFailed, resp.StatusCode, f.Name)
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if strings.Contains(ct, "text/html") {
			resp.Body.Close()
			return fmt.Errorf("%w: unexpected HTML response for %s", ErrDownloadFailed, f.Name)
		}

		tmp, err := os.CreateTemp(destDir, f.Name+".*.tmp")
		if err != nil {
			resp.Body.Close()
			return err
		}
		tmpPath := tmp.Name()
		basePct := float64(idx) / float64(len(files)) * 100
		spanPct := 100.0 / float64(len(files))

		err = streamToFileBounded(ctx, resp.Body, tmp, resp.ContentLength, MaxSDModelFileBytes, fmt.Sprintf("Downloading %s (%d/%d)...", f.Name, idx+1, len(files)), func(d, tot float64, msg string) {
			if progress != nil && tot > 0 {
				progress(basePct+(d/tot)*spanPct, 100, msg)
			}
		})
		resp.Body.Close()
		_ = tmp.Close()
		if err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		if err := replaceFileAtomic(tmpPath, destPath); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
	}

	if progress != nil {
		progress(100, 100, "Local AI model ready")
	}
	return nil
}

func streamToFileBounded(ctx context.Context, src io.Reader, dst *os.File, contentLen, maxBytes int64, label string, progress func(done, total float64, msg string)) error {
	limited := io.LimitReader(src, maxBytes+1)
	buf := make([]byte, 64*1024)
	var written int64
	var lastEmit time.Time
	sha := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := limited.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxBytes {
				return fmt.Errorf("%w: download exceeds maximum size", ErrDownloadFailed)
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
			_, _ = sha.Write(buf[:n])
			if progress != nil && time.Since(lastEmit) >= 100*time.Millisecond {
				lastEmit = time.Now()
				pct := 50.0
				if contentLen > 0 {
					pct = (float64(written) / float64(contentLen)) * 100
				}
				progress(min(99, pct), 100, fmt.Sprintf("%s (%.1f MB)", label, float64(written)/(1024*1024)))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(rerr.Error()))
		}
	}
	_ = hex.EncodeToString(sha.Sum(nil))
	return dst.Sync()
}
