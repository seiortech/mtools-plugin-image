package imgproc

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/seiortech/mtools-sdk/job"
)

// HistoryItem aliases the canonical SDK job.HistoryEntry schema.
type HistoryItem = job.HistoryEntry

// HistoryRepository abstracts history persistence for tests and LiveUI.
type HistoryRepository = job.HistoryRepository[job.HistoryEntry]

// HistoryStore persists image processing history to JSON.
type HistoryStore = job.HistoryStore[job.HistoryEntry]

// NewHistoryStore initializes the history store inside the plugin data directory.
func NewHistoryStore(dataDir string) *HistoryStore {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "mtools-plugin-image")
	}
	return job.NewHistoryStore[job.HistoryEntry](filepath.Join(dir, "history.json"))
}
