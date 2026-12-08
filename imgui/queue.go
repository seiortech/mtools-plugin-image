package imgui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disintegration/imaging"
	"github.com/seiortech/mtools-plugin-image/internal/imgproc"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (u *LiveUI) handleQueueEventLocked(event pluginapi.UIEvent, session *pluginapi.UISession) eventOutcome {
	switch event.Node {
	case "btn.queue_toggle":
		u.queueExpanded = !u.queueExpanded
		return handledOutcome(true, -1)

	case "btn.add_images", "btn.queue_add", "empty.state":
		if u.running {
			return handledOutcome(false, -1)
		}
		paths := splitPickerPaths(event.Value)
		if len(paths) > 0 {
			if len(paths) <= 8 {
				u.addPathsLocked(paths)
				u.syncSelectedPreviewFromCacheLocked()
				return eventOutcome{
					handled:        true,
					shouldRender:   true,
					previewDelay:   0,
					scheduleThumbs: true,
				}
			}
			u.startProbeWorkerLocked(paths, session)
		}
		return handledOutcome(true, -1)

	case "btn.prev_image", "nav.prev_image":
		if u.stepSelectedLocked(-1) {
			return eventOutcome{
				handled:        true,
				shouldRender:   true,
				previewDelay:   15 * time.Millisecond,
				scheduleThumbs: true,
			}
		}
		return handledOutcome(true, -1)

	case "btn.next_image", "nav.next_image":
		if u.stepSelectedLocked(1) {
			return eventOutcome{
				handled:        true,
				shouldRender:   true,
				previewDelay:   15 * time.Millisecond,
				scheduleThumbs: true,
			}
		}
		return handledOutcome(true, -1)

	case "btn.queue_prev_page":
		if u.queuePage > 0 {
			u.queuePage--
			return eventOutcome{
				handled:        true,
				shouldRender:   true,
				previewDelay:   -1,
				scheduleThumbs: true,
			}
		}
		return handledOutcome(false, -1)

	case "btn.queue_next_page":
		maxPage := max(0, (len(u.items)-1)/queuePageSize)
		if u.queuePage < maxPage {
			u.queuePage++
			return eventOutcome{
				handled:        true,
				shouldRender:   true,
				previewDelay:   -1,
				scheduleThumbs: true,
			}
		}
		return handledOutcome(false, -1)

	case "btn.clear_all":
		if u.running {
			return handledOutcome(false, -1)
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
		var rm []string
		rm = append(rm, u.beforeAssets.DrainAll()...)
		rm = append(rm, u.thumbAssets.DrainAll()...)
		if u.afterSlotFile != "" {
			rm = append(rm, u.afterSlotFile)
			u.afterSlotFile = ""
		}
		return eventOutcome{
			handled:      true,
			shouldRender: true,
			previewDelay: -1,
			removeAssets: rm,
		}

	case "btn.remove_item":
		if u.running {
			return handledOutcome(false, -1)
		}
		rm, evicted := u.removeItemAtLocked(u.selectedIdx)
		out := eventOutcome{
			handled:      true,
			shouldRender: true,
			previewDelay: -1,
			removeAssets: evicted,
		}
		if rm {
			out.scheduleThumbs = true
			out.previewDelay = 15 * time.Millisecond
		}
		return out

	case "btn.add_folder":
		if u.running {
			return handledOutcome(false, -1)
		}
		dir := strings.TrimSpace(event.Value)
		if dir != "" {
			entries, rerr := os.ReadDir(dir)
			if rerr != nil {
				if u.lastSession != nil {
					u.lastSession.Logger().Warn("failed to read image folder", "component", "liveui", "error", pluginapi.RedactString(rerr.Error()))
				}
			} else {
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
							delay := 15 * time.Millisecond
							if addedFirst {
								delay = 0
							}
							return eventOutcome{
								handled:        true,
								shouldRender:   true,
								previewDelay:   delay,
								scheduleThumbs: true,
							}
						}
					} else {
						u.startProbeWorkerLocked(paths, session)
					}
				}
			}
		}
		return handledOutcome(true, -1)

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
			return eventOutcome{
				handled:        true,
				shouldRender:   true,
				previewDelay:   15 * time.Millisecond,
				scheduleThumbs: true,
			}
		}
		return handledOutcome(true, -1)
	}

	if strings.HasPrefix(event.Node, "queue.select.") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(event.Node, "queue.select.")); err == nil {
			if idx >= 0 && idx < len(u.items) {
				if u.selectedIdx == idx {
					return handledOutcome(false, -1)
				}
				u.selectedIdx = idx
				u.queuePage = idx / queuePageSize
				u.resetTransientEditStateLocked()
				u.syncSelectedPreviewFromCacheLocked()
				return eventOutcome{
					handled:        true,
					shouldRender:   true,
					previewDelay:   15 * time.Millisecond,
					scheduleThumbs: true,
				}
			}
		}
		return handledOutcome(false, -1)
	}

	if strings.HasPrefix(event.Node, "queue.rm.") {
		if u.running {
			return handledOutcome(false, -1)
		}
		if idx, err := strconv.Atoi(strings.TrimPrefix(event.Node, "queue.rm.")); err == nil {
			changed, evicted := u.removeItemAtLocked(idx)
			out := eventOutcome{
				handled:      true,
				shouldRender: true,
				previewDelay: -1,
				removeAssets: evicted,
			}
			if changed {
				out.scheduleThumbs = true
				out.previewDelay = 15 * time.Millisecond
			}
			return out
		}
		return handledOutcome(false, -1)
	}

	return eventOutcome{}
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
		seen[imgproc.CaseFoldPath(it.Path)] = struct{}{}
	}
	for _, p := range paths {
		key := imgproc.CaseFoldPath(p)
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
		existing[imgproc.CaseFoldPath(it.Path)] = struct{}{}
	}

	u.wg.Add(1)
	go u.runProbeWorker(pCtx, gen, paths, existing, session)
}

func (u *LiveUI) runProbeWorker(ctx context.Context, gen uint64, paths []string, existing map[string]struct{}, session *pluginapi.UISession) {
	defer u.wg.Done()

	var unique []string
	for _, p := range paths {
		key := imgproc.CaseFoldPath(p)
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
					curSet[imgproc.CaseFoldPath(cur.Path)] = struct{}{}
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
					key := imgproc.CaseFoldPath(it.Path)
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
			data, err := imgproc.EncodeFastPNG(thumb)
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
