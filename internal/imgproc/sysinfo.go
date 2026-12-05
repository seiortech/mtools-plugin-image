package imgproc

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// PreflightTier classifies how well the host hardware matches a local model's specs.
type PreflightTier string

const (
	PreflightOK               PreflightTier = "ok"
	PreflightBelowRecommended PreflightTier = "below_recommended"
	PreflightBelowMinimum     PreflightTier = "below_minimum"
)

// SystemHardwareInfo holds detected RAM and free disk space for preflight checks.
type SystemHardwareInfo struct {
	TotalRAMBytes uint64
	FreeDiskBytes uint64
	DiskPath      string
	CPUCores      int
	GOOS          string
	GOARCH        string
	RAMKnown      bool
	DiskKnown     bool
}

// LocalPreflightReport summarizes hardware readiness and any blocking disk shortfall.
type LocalPreflightReport struct {
	Tier                   PreflightTier
	Requirements           LocalHardwareRequirements
	Hardware               SystemHardwareInfo
	DiskBlockedForDownload bool
	MissingDiskGB          float64
	Reasons                []string
}

// ProbeSystemHardware detects system RAM and free disk space on targetDir (or its nearest existing ancestor).
func ProbeSystemHardware(targetDir string) SystemHardwareInfo {
	info := SystemHardwareInfo{
		DiskPath: existingAncestorPath(targetDir),
		CPUCores: runtime.NumCPU(),
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
	}
	if ram, ok := probeTotalRAMBytes(); ok && ram > 0 {
		info.TotalRAMBytes = ram
		info.RAMKnown = true
	}
	if info.DiskPath != "" {
		if free, ok := probeFreeDiskBytes(info.DiskPath); ok {
			info.FreeDiskBytes = free
			info.DiskKnown = true
		}
	}
	return info
}

func existingAncestorPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		if home, err := os.UserHomeDir(); err == nil {
			p = home
		} else {
			p = "."
		}
	}
	cur := filepath.Clean(p)
	for {
		if st, err := os.Stat(cur); err == nil && st.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}

func bytesToGB(b uint64) float64 {
	return float64(b) / (1024 * 1024 * 1024)
}

// EvaluateLocalPreflight evaluates hardware headroom against Minimum and Recommended tiers.
func EvaluateLocalPreflight(req LocalHardwareRequirements, hw SystemHardwareInfo, needsDownload bool) LocalPreflightReport {
	report := LocalPreflightReport{
		Tier:         PreflightOK,
		Requirements: req,
		Hardware:     hw,
	}

	ramGB := bytesToGB(hw.TotalRAMBytes)
	diskGB := bytesToGB(hw.FreeDiskBytes)

	if needsDownload && req.DownloadSizeGB > 0 && hw.DiskKnown {
		needed := req.DownloadSizeGB + 0.5
		if diskGB < needed {
			report.Tier = PreflightBelowMinimum
			report.DiskBlockedForDownload = true
			report.MissingDiskGB = needed - diskGB
			report.Reasons = append(report.Reasons, fmt.Sprintf("Free disk %.1f GB is below %.1f GB needed for download", diskGB, needed))
		}
	}

	if hw.RAMKnown && req.Minimum.RAMGB > 0 && ramGB < float64(req.Minimum.RAMGB)-0.25 {
		report.Tier = PreflightBelowMinimum
		report.Reasons = append(report.Reasons, fmt.Sprintf("System RAM %.1f GB is below minimum %d GB", ramGB, req.Minimum.RAMGB))
	} else if hw.RAMKnown && req.Recommended.RAMGB > 0 && ramGB < float64(req.Recommended.RAMGB)-0.25 {
		if report.Tier == PreflightOK {
			report.Tier = PreflightBelowRecommended
		}
		report.Reasons = append(report.Reasons, fmt.Sprintf("System RAM %.1f GB is below recommended %d GB", ramGB, req.Recommended.RAMGB))
	}

	if hw.DiskKnown && req.Minimum.DiskGB > 0 && diskGB < float64(req.Minimum.DiskGB) {
		report.Tier = PreflightBelowMinimum
		if !report.DiskBlockedForDownload {
			report.Reasons = append(report.Reasons, fmt.Sprintf("Free disk %.1f GB is below minimum %d GB", diskGB, req.Minimum.DiskGB))
		}
	} else if hw.DiskKnown && req.Recommended.DiskGB > 0 && diskGB < float64(req.Recommended.DiskGB) {
		if report.Tier == PreflightOK {
			report.Tier = PreflightBelowRecommended
		}
		report.Reasons = append(report.Reasons, fmt.Sprintf("Free disk %.1f GB is below recommended %d GB", diskGB, req.Recommended.DiskGB))
	}

	return report
}
