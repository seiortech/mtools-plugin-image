package imgui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

func writeTinyPNG(t *testing.T, dir, name string) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 32, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 32; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 74, G: 93, B: 69, A: 200})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func countCanvasOps(n pluginapi.UINode) int {
	total := 0
	if n.Kind == pluginapi.UINodeCanvas {
		if props, err := pluginapi.DecodeProps[pluginapi.UICanvasProps](n); err == nil {
			total += len(props.Ops)
		}
	}
	for _, ch := range n.Children {
		total += countCanvasOps(ch)
	}
	return total
}

func countNodes(n pluginapi.UINode) int {
	total := 1
	for _, ch := range n.Children {
		total += countNodes(ch)
	}
	return total
}

func findLiveNodeByID(n pluginapi.UINode, id string) *pluginapi.UINode {
	if n.ID == id {
		return &n
	}
	for _, ch := range n.Children {
		if found := findLiveNodeByID(ch, id); found != nil {
			return found
		}
	}
	return nil
}
