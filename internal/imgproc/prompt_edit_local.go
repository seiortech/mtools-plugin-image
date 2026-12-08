package imgproc

import (
	"bufio"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

var sdStepPattern = regexp.MustCompile(`(?i)\b(?:step\s+)?(\d+)\s*/\s*(\d+)\b`)

// LocalSDPromptEngine runs local prompt edits via the external sd-cli subprocess.
type LocalSDPromptEngine struct{}

func NewLocalSDPromptEngine() *LocalSDPromptEngine {
	return &LocalSDPromptEngine{}
}

func (e *LocalSDPromptEngine) Edit(ctx context.Context, req PromptEditRequest, progress func(done, total float64, msg string)) (PromptEditResult, error) {
	if err := ctx.Err(); err != nil {
		return PromptEditResult{}, err
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return PromptEditResult{}, ErrEmptyPrompt
	}
	sdBin := ResolveSDCLIEngine(req.SharedToolsDir, req.DataDir, req.SDCLIPath)
	if sdBin == "" {
		return PromptEditResult{}, ErrMissingLocalEngine
	}
	files, ok := ResolveLocalPromptModelFiles(req.SharedToolsDir, req.DataDir, req.Profile)
	if !ok {
		return PromptEditResult{}, ErrMissingLocalModel
	}

	jobDir, err := os.MkdirTemp("", "mtools-sd-*")
	if err != nil {
		return PromptEditResult{}, err
	}
	defer os.RemoveAll(jobDir)

	inPath := filepath.Join(jobDir, "input.png")
	outPath := filepath.Join(jobDir, "output.png")
	if err := writeNRGBAPNGFile(inPath, req.Source); err != nil {
		return PromptEditResult{}, err
	}

	var maskPath string
	bw, bh := req.Source.Bounds().Dx(), req.Source.Bounds().Dy()
	if len(req.Mask) == bw*bh {
		maskBytes, merr := buildBinaryMaskPNG(req.Mask, bw, bh)
		if merr != nil {
			return PromptEditResult{}, merr
		}
		maskPath = filepath.Join(jobDir, "mask.png")
		if err := os.WriteFile(maskPath, maskBytes, 0o600); err != nil {
			return PromptEditResult{}, err
		}
	}

	args := buildSDCLIArgs(req, files, inPath, maskPath, outPath)
	log := pluginapi.LoggerFromContext(ctx).With("component", "prompt")
	log.Info("starting local sd-cli edit", "bin", filepath.Base(sdBin))
	cmd := exec.CommandContext(ctx, sdBin, args...)
	prepareCommand(cmd)
	cmd.Dir = jobDir
	cmd.Env = restrictedSubprocessEnv()

	pr, pw, err := os.Pipe()
	if err != nil {
		return PromptEditResult{}, err
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	if progress != nil {
		progress(5, 100, "Starting local AI engine...")
	}
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return PromptEditResult{}, fmt.Errorf("%w: %s", ErrAIProviderFailed, pluginapi.RedactString(err.Error()))
	}
	_ = pw.Close()

	var lastLines []string
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 4096), 64*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if len(lastLines) >= 6 {
			lastLines = append(lastLines[1:], line)
		} else {
			lastLines = append(lastLines, line)
		}
		if progress != nil {
			if cur, tot, ok := parseSDProgressLine(line); ok && tot > 0 {
				pct := 10 + (float64(cur)/float64(tot))*85
				progress(min(95, pct), 100, fmt.Sprintf("Step %d / %d", cur, tot))
			}
		}
	}
	_ = pr.Close()

	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return PromptEditResult{}, ctx.Err()
	}
	if waitErr != nil {
		log.Warn("local sd-cli edit failed", "bin", filepath.Base(sdBin), "err", pluginapi.RedactString(waitErr.Error()))
		detail := pluginapi.RedactString(strings.Join(lastLines, " | "))
		if detail != "" {
			return PromptEditResult{}, fmt.Errorf("%w: %s", ErrAIProviderFailed, pluginapi.TruncateUTF8(detail, 240))
		}
		return PromptEditResult{}, fmt.Errorf("%w: %s", ErrAIProviderFailed, pluginapi.RedactString(waitErr.Error()))
	}

	img, _, err := DecodeImage(outPath, 0, 0)
	if err != nil {
		return PromptEditResult{}, fmt.Errorf("%w: local engine did not produce a valid output image", ErrAIProviderFailed)
	}
	log.Info("local sd-cli edit complete", "bin", filepath.Base(sdBin))
	return PromptEditResult{Image: imageToNRGBACopy(img)}, nil
}

func buildSDCLIArgs(req PromptEditRequest, files LocalResolvedFiles, inPath, maskPath, outPath string) []string {
	steps := req.Steps
	if steps <= 0 {
		steps = req.Profile.DefaultSteps
	}
	if steps <= 0 {
		steps = 20
	}
	cfgScale := req.Profile.DefaultCFG
	if cfgScale <= 0 {
		if files.IsFlux {
			cfgScale = 1.0
		} else {
			cfgScale = 7.5
		}
	}
	strength := req.Strength
	if strength <= 0 {
		strength = 0.75
	}
	strength = clampFloatRange(strength, 0.1, 1.0)

	var args []string
	if files.IsFlux {
		args = []string{
			"--diffusion-model", files.ModelPath,
			"--vae", files.VAEPath,
			"--clip_l", files.ClipLPath,
			"--t5xxl", files.T5XXLPath,
			"-r", inPath,
			"-p", req.Prompt,
			"--steps", strconv.Itoa(steps),
			"--cfg-scale", fmt.Sprintf("%.2f", cfgScale),
			"-s", strconv.FormatInt(req.Seed, 10),
			"-o", outPath,
		}
	} else {
		args = []string{
			"--mode", "img2img",
			"-m", files.ModelPath,
			"--init-img", inPath,
			"-p", req.Prompt,
			"--strength", fmt.Sprintf("%.2f", strength),
			"--steps", strconv.Itoa(steps),
			"--cfg-scale", fmt.Sprintf("%.2f", cfgScale),
			"-s", strconv.FormatInt(req.Seed, 10),
			"-o", outPath,
		}
		if maskPath != "" {
			args = append(args, "--mask", maskPath)
		}
		if strings.TrimSpace(req.NegativePrompt) != "" {
			args = append(args, "-n", req.NegativePrompt)
		}
	}
	return args
}

func parseSDProgressLine(line string) (cur, total int, ok bool) {
	m := sdStepPattern.FindStringSubmatch(line)
	if len(m) != 3 {
		return 0, 0, false
	}
	c, err1 := strconv.Atoi(m[1])
	t, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil || t <= 0 || c < 0 || c > t {
		return 0, 0, false
	}
	return c, t, true
}

func restrictedSubprocessEnv() []string {
	allow := []string{
		"PATH", "HOME", "USERPROFILE", "TMPDIR", "TEMP", "TMP",
		"SYSTEMROOT", "WINDIR", "VK_ICD_FILENAMES", "CUDA_VISIBLE_DEVICES",
		"HIP_VISIBLE_DEVICES", "XDG_CACHE_HOME", "LD_LIBRARY_PATH",
	}
	var env []string
	for _, k := range allow {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func writeNRGBAPNGFile(path string, img *image.NRGBA) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(f, img); err != nil {
		return err
	}
	return f.Sync()
}
