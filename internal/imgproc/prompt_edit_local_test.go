package imgproc

import (
	"context"
	"errors"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func buildFakeSDCLIBinary(t *testing.T, dir string) string {
	t.Helper()
	src := `package main
import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"time"
)
func main() {
	var outPath string
	var slow bool
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "-o" && i+1 < len(os.Args) {
			outPath = os.Args[i+1]
		}
		if strings.Contains(os.Args[i], "SLOW_RUN") {
			slow = true
		}
	}
	if slow {
		fmt.Fprintln(os.Stderr, "step 1/10")
		time.Sleep(10 * time.Second)
	}
	fmt.Fprintln(os.Stderr, "step 1/2")
	fmt.Fprintln(os.Stderr, "step 2/2")
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 40, G: 210, B: 60, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	if err := os.WriteFile(outPath, buf.Bytes(), 0o600); err != nil {
		os.Exit(2)
	}
}
`
	srcPath := filepath.Join(dir, "fake_sd.go")
	if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	binName := "fake-sd-cli"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dir, binName)
	cmd := exec.Command("go", "build", "-o", binPath, srcPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake sd-cli: %v\n%s", err, string(out))
	}
	return binPath
}

func TestPromptEditLocalSubprocessAndCancel(t *testing.T) {
	dir := t.TempDir()
	binPath := buildFakeSDCLIBinary(t, dir)
	modelPath := filepath.Join(dir, "model.safetensors")
	if err := os.WriteFile(modelPath, []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}

	eng := NewLocalSDPromptEngine()

	// 1. Missing engine error
	_, err := eng.Edit(context.Background(), PromptEditRequest{
		Profile: AIModelProfile{ID: "c1", Mode: "local", Provider: AIProviderLocalSDCPP, ModelPath: modelPath},
		Source:  makeTestNRGBA(8, 8, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
		Prompt:  "test",
	}, nil)
	if !errors.Is(err, ErrMissingLocalEngine) {
		t.Fatalf("expected ErrMissingLocalEngine, got %v", err)
	}

	// 2. Successful run + progress parsing
	var gotProgress bool
	res, err := eng.Edit(context.Background(), PromptEditRequest{
		Profile:   AIModelProfile{ID: "c1", Mode: "local", Provider: AIProviderLocalSDCPP, ModelPath: modelPath},
		Source:    makeTestNRGBA(8, 8, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
		Prompt:    "green forest",
		SDCLIPath: binPath,
	}, func(done, total float64, msg string) {
		if strings.Contains(msg, "Step") {
			gotProgress = true
		}
	})
	if err != nil {
		t.Fatalf("Local Edit failed: %v", err)
	}
	if !gotProgress || res.Image.NRGBAAt(0, 0).G != 210 {
		t.Fatalf("gotProgress=%v pixel=%+v", gotProgress, res.Image.NRGBAAt(0, 0))
	}

	// 3. Cancellation kills subprocess promptly
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, cerr := eng.Edit(ctx, PromptEditRequest{
		Profile:   AIModelProfile{ID: "c1", Mode: "local", Provider: AIProviderLocalSDCPP, ModelPath: modelPath},
		Source:    makeTestNRGBA(8, 8, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
		Prompt:    "SLOW_RUN",
		SDCLIPath: binPath,
	}, nil)
	if !errors.Is(cerr, context.DeadlineExceeded) && !errors.Is(cerr, context.Canceled) {
		t.Fatalf("expected context cancellation error, got %v", cerr)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("expected prompt cancellation, took %v", time.Since(start))
	}
}
