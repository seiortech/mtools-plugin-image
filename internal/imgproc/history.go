package imgproc

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/job"
)

// HistoryItem records metadata of a completed Image Utility batch job.
type HistoryItem struct {
	ID          string    `json:"id"`
	Operation   string    `json:"operation"`
	Summary     string    `json:"summary"`
	OutputDir   string    `json:"output_dir"`
	FileCount   int       `json:"file_count"`
	SavedBytes  int64     `json:"saved_bytes"`
	CompletedAt time.Time `json:"completed_at"`
}

// GetID implements job.HistoryRecord.
func (h HistoryItem) GetID() string {
	return h.ID
}

// HistoryStore persists image processing history to JSON.
type HistoryStore = job.HistoryStore[HistoryItem]

// NewHistoryStore initializes the history store inside the plugin data directory.
func NewHistoryStore(dataDir string) *HistoryStore {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "mtools-plugin-image")
	}
	return job.NewHistoryStore[HistoryItem](filepath.Join(dir, "history.json"))
}
