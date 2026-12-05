package imgproc

import "testing"

func TestEvaluateLocalPreflightTiers(t *testing.T) {
	reqs := LocalHardwareRequirements{
		DownloadSizeGB: 4.0,
		Minimum: HardwareTier{
			RAMGB:  8,
			VRAMGB: 4,
			DiskGB: 6,
		},
		Recommended: HardwareTier{
			RAMGB:  16,
			VRAMGB: 8,
			DiskGB: 12,
		},
	}

	gb := func(n uint64) uint64 { return n * 1024 * 1024 * 1024 }

	// 1. Meets Recommended
	okRep := EvaluateLocalPreflight(reqs, SystemHardwareInfo{
		TotalRAMBytes: gb(32),
		FreeDiskBytes: gb(40),
		RAMKnown:      true,
		DiskKnown:     true,
	}, true)
	if okRep.Tier != PreflightOK || okRep.DiskBlockedForDownload {
		t.Fatalf("expected PreflightOK, got %+v", okRep)
	}

	// 2. Below Recommended (12 GB RAM vs 16 GB Rec)
	midRep := EvaluateLocalPreflight(reqs, SystemHardwareInfo{
		TotalRAMBytes: gb(12),
		FreeDiskBytes: gb(40),
		RAMKnown:      true,
		DiskKnown:     true,
	}, false)
	if midRep.Tier != PreflightBelowRecommended || midRep.DiskBlockedForDownload {
		t.Fatalf("expected PreflightBelowRecommended, got %+v", midRep)
	}

	// 3. Below Minimum RAM (4 GB RAM vs 8 GB Min)
	lowRAM := EvaluateLocalPreflight(reqs, SystemHardwareInfo{
		TotalRAMBytes: gb(4),
		FreeDiskBytes: gb(40),
		RAMKnown:      true,
		DiskKnown:     true,
	}, false)
	if lowRAM.Tier != PreflightBelowMinimum || lowRAM.DiskBlockedForDownload {
		t.Fatalf("expected PreflightBelowMinimum without disk block, got %+v", lowRAM)
	}

	// 4. Insufficient Disk for Download (2 GB free vs 4.5 GB needed)
	lowDisk := EvaluateLocalPreflight(reqs, SystemHardwareInfo{
		TotalRAMBytes: gb(16),
		FreeDiskBytes: gb(2),
		RAMKnown:      true,
		DiskKnown:     true,
	}, true)
	if lowDisk.Tier != PreflightBelowMinimum || !lowDisk.DiskBlockedForDownload || lowDisk.MissingDiskGB <= 0 {
		t.Fatalf("expected DiskBlockedForDownload=true, got %+v", lowDisk)
	}
}

func TestProbeSystemHardware(t *testing.T) {
	hw := ProbeSystemHardware(t.TempDir())
	if !hw.DiskKnown || hw.FreeDiskBytes == 0 {
		t.Fatalf("expected known free disk bytes, got %+v", hw)
	}
	if !hw.RAMKnown || hw.TotalRAMBytes == 0 {
		t.Fatalf("expected known total RAM bytes, got %+v", hw)
	}
}
