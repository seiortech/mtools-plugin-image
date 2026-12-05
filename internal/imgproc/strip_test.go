package imgproc

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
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

func TestStripEdgeCasesAndOrientationRoundtrip(t *testing.T) {
	// JPEG APP2 ICC_PROFILE preserved, MPF stripped when preserveICC=true
	var jpg bytes.Buffer
	jpg.Write([]byte{0xFF, 0xD8})
	iccPayload := append([]byte("ICC_PROFILE\x00"), []byte{1, 1, 0, 0}...)
	mpfPayload := append([]byte("MPF\x00"), []byte{0, 0, 0, 0}...)
	writeSeg := func(marker byte, payload []byte) {
		jpg.Write([]byte{0xFF, marker})
		_ = binary.Write(&jpg, binary.BigEndian, uint16(len(payload)+2))
		jpg.Write(payload)
	}
	writeSeg(0xE2, iccPayload)
	writeSeg(0xE2, mpfPayload)
	jpg.Write([]byte{0xFF, 0xDA, 0x00, 0x04, 0x00, 0x00, 0xFF, 0xD9})

	stripped, err := StripMetadataLossless(jpg.Bytes(), FormatJPG, true)
	if err != nil {
		t.Fatalf("StripMetadataLossless: %v", err)
	}
	if !bytes.Contains(stripped, []byte("ICC_PROFILE\x00")) {
		t.Fatalf("expected ICC_PROFILE to be preserved")
	}
	if bytes.Contains(stripped, []byte("MPF\x00")) {
		t.Fatalf("expected non-ICC APP2 MPF segment to be stripped")
	}

	// PNG corrupt huge chunk length rejected cleanly
	corruptPNG := append([]byte(nil), pngMagic...)
	corruptPNG = append(corruptPNG, 0xFF, 0xFF, 0xFF, 0xFF, 't', 'E', 'X', 't', 0, 0, 0, 0)
	if _, err := StripMetadataLossless(corruptPNG, FormatPNG, true); err == nil {
		t.Fatalf("expected corrupt PNG chunk length error")
	}

	// WebP VP8X flags cleared + EXIF dropped
	var webpBuf bytes.Buffer
	webpBuf.WriteString("RIFF\x00\x00\x00\x00WEBP")
	webpBuf.WriteString("VP8X")
	_ = binary.Write(&webpBuf, binary.LittleEndian, uint32(10))
	webpBuf.Write([]byte{0x2C, 0, 0, 0, 1, 0, 0, 1, 0, 0}) // ICC(0x20)|EXIF(0x08)|XMP(0x04) = 0x2C
	webpBuf.WriteString("EXIF")
	_ = binary.Write(&webpBuf, binary.LittleEndian, uint32(4))
	webpBuf.Write([]byte("abcd"))
	wb := webpBuf.Bytes()
	binary.LittleEndian.PutUint32(wb[4:8], uint32(len(wb)-8))

	cleanWebP, err := StripMetadataLossless(wb, FormatWebP, true)
	if err != nil {
		t.Fatalf("stripWebP: %v", err)
	}
	if bytes.Contains(cleanWebP, []byte("EXIF")) {
		t.Fatalf("expected WebP EXIF chunk to be dropped")
	}
	if cleanWebP[20] != 0x20 {
		t.Fatalf("expected VP8X flags to preserve only ICC (0x20), got 0x%02x", cleanWebP[20])
	}

	// Exact asymmetric 3x2 pixel verification for ApplyOrientation 2..8
	// Upright 3x2 image with distinct markers:
	// (0,0)=R, (2,0)=G, (0,1)=B
	src := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	rCol := color.NRGBA{R: 255, A: 255}
	gCol := color.NRGBA{G: 255, A: 255}
	bCol := color.NRGBA{B: 255, A: 255}
	src.SetNRGBA(0, 0, rCol)
	src.SetNRGBA(2, 0, gCol)
	src.SetNRGBA(0, 1, bCol)

	// Orientation 6 (Rotate 90 CW): 3x2 -> 2x3; (0,0)->(1,0), (2,0)->(1,2), (0,1)->(0,0)
	o6 := ApplyOrientation(src, 6)
	if o6.Bounds().Dx() != 2 || o6.Bounds().Dy() != 3 {
		t.Fatalf("orient 6 dims = %dx%d, want 2x3", o6.Bounds().Dx(), o6.Bounds().Dy())
	}
	if got := color.NRGBAModel.Convert(o6.At(1, 0)).(color.NRGBA); got != rCol {
		t.Fatalf("orient 6 (1,0) = %+v, want R", got)
	}
	if got := color.NRGBAModel.Convert(o6.At(0, 0)).(color.NRGBA); got != bCol {
		t.Fatalf("orient 6 (0,0) = %+v, want B", got)
	}

	// Orientation 8 (Rotate 270 CW): 3x2 -> 2x3; (0,0)->(0,2), (2,0)->(0,0), (0,1)->(1,2)
	o8 := ApplyOrientation(src, 8)
	if got := color.NRGBAModel.Convert(o8.At(0, 0)).(color.NRGBA); got != gCol {
		t.Fatalf("orient 8 (0,0) = %+v, want G", got)
	}
	if got := color.NRGBAModel.Convert(o8.At(0, 2)).(color.NRGBA); got != rCol {
		t.Fatalf("orient 8 (0,2) = %+v, want R", got)
	}
}

func TestStripLosslessEdgeCases(t *testing.T) {
	// 1. Truncated JPEG & PNG must be rejected
	if _, err := stripJPEG([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x10}, false); err == nil {
		t.Fatal("expected error for truncated JPEG")
	}
	if _, err := stripPNG([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 5}, false); err == nil {
		t.Fatal("expected error for truncated PNG")
	}

	// 2. Odd-length final WebP chunk without trailing padding must not panic
	oddWebP := []byte{
		'R', 'I', 'F', 'F', 15, 0, 0, 0, 'W', 'E', 'B', 'P',
		'V', 'P', '8', ' ', 3, 0, 0, 0, 1, 2, 3,
	}
	outWebP, err := stripWebP(oddWebP, false)
	if err != nil {
		t.Fatalf("stripWebP odd-length chunk: %v", err)
	}
	if len(outWebP) < 12 {
		t.Fatalf("unexpected stripped WebP length %d", len(outWebP))
	}

	// 3. SVG stripping: removes rdf:RDF, sodipodi:namedview, inkscape:export-filename, title, desc; preserves CDATA
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" xmlns:inkscape="http://www.inkscape.org/namespaces/inkscape" width="10" height="10" inkscape:export-filename="/tmp/secret.png"><title>Secret</title><desc>Notes</desc><rdf:RDF><Work/></rdf:RDF><sodipodi:namedview/><style><![CDATA[.a{fill:red}]]></style><rect width="10" height="10"/></svg>`)
	cleanSVG := stripSVG(svg)
	s := string(cleanSVG)
	for _, forbidden := range []string{"Secret", "Notes", "rdf:RDF", "sodipodi:namedview", "inkscape:export-filename"} {
		if bytes.Contains(cleanSVG, []byte(forbidden)) {
			t.Fatalf("stripped SVG still contains %q: %s", forbidden, s)
		}
	}
	if !bytes.Contains(cleanSVG, []byte("<![CDATA[.a{fill:red}]]>")) {
		t.Fatalf("stripped SVG lost CDATA: %s", s)
	}
}
