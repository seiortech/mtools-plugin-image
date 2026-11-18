package imgproc

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func buildTestJPEGWithEXIF(t *testing.T, rawJPG []byte) []byte {
	t.Helper()
	// Verify SOI marker
	if len(rawJPG) < 2 || rawJPG[0] != 0xFF || rawJPG[1] != 0xD8 {
		t.Fatalf("not a valid JPEG")
	}
	// Minimal TIFF/EXIF APP1 payload with GPS IFD pointer tag (0x8825) or Make tag
	tiff := []byte{
		'I', 'I', 0x2A, 0x00, // Little-endian TIFF
		0x08, 0x00, 0x00, 0x00, // Offset to IFD0 = 8
		0x01, 0x00, // 1 entry
		0x0F, 0x01, // Tag 0x010F (Make)
		0x02, 0x00, // ASCII
		0x06, 0x00, 0x00, 0x00, // Count 6
		0x1A, 0x00, 0x00, 0x00, // Offset 26
		0x00, 0x00, 0x00, 0x00, // Next IFD = 0
		'C', 'a', 'n', 'o', 'n', 0x00,
	}
	app1Body := append([]byte("Exif\x00\x00"), tiff...)
	segLen := uint16(len(app1Body) + 2)

	var out bytes.Buffer
	out.Write(rawJPG[:2])
	out.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&out, binary.BigEndian, segLen)
	out.Write(app1Body)
	out.Write(rawJPG[2:])
	return out.Bytes()
}

func TestStripJPEGMetadataLossless(t *testing.T) {
	dir := t.TempDir()
	pngPath := createTestPNG(t, dir, "src.png", 64, 64)
	img, _, err := DecodeImage(pngPath, 0, 0)
	if err != nil {
		t.Fatalf("DecodeImage: %v", err)
	}
	var jpgBuf bytes.Buffer
	if err := EncodeImage(&jpgBuf, img, FormatJPG, 85); err != nil {
		t.Fatalf("EncodeImage: %v", err)
	}
	withEXIF := buildTestJPEGWithEXIF(t, jpgBuf.Bytes())
	jpgPath := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(jpgPath, withEXIF, 0o644); err != nil {
		t.Fatalf("write jpg: %v", err)
	}

	probed, err := ProbeFile(jpgPath)
	if err != nil {
		t.Fatalf("ProbeFile: %v", err)
	}
	if !probed.Meta.HasEXIF {
		t.Fatalf("expected HasEXIF=true before strip, got %+v", probed.Meta)
	}

	stripped, err := StripMetadataLossless(withEXIF, FormatJPG, true)
	if err != nil {
		t.Fatalf("StripMetadataLossless: %v", err)
	}
	outPath := filepath.Join(dir, "clean.jpg")
	if err := os.WriteFile(outPath, stripped, 0o644); err != nil {
		t.Fatalf("write clean jpg: %v", err)
	}

	cleanItem, err := ProbeFile(outPath)
	if err != nil {
		t.Fatalf("ProbeFile(clean): %v", err)
	}
	if cleanItem.Meta.HasEXIF || cleanItem.Meta.HasGPS || cleanItem.Meta.HasXMP {
		t.Fatalf("expected all metadata stripped, got %+v", cleanItem.Meta)
	}
	if cleanItem.Width != 64 || cleanItem.Height != 64 {
		t.Fatalf("expected 64x64 after lossless strip, got %dx%d", cleanItem.Width, cleanItem.Height)
	}
}
