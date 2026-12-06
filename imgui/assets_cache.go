package imgui

import (
	"bytes"
	"container/list"
	"fmt"
	"hash/fnv"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
