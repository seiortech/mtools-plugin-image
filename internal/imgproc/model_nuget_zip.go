package imgproc

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

type zipCDEntry struct {
	name       string
	method     uint16
	crc32      uint32
	compSize   uint64
	uncompSize uint64
	lhOff      uint64
}

func fetchONNXRuntimeFromNuGet(
	ctx context.Context,
	client *http.Client,
	nupkgURL, targetDir string,
	spec onnxRuntimeSpec,
	expectedSHA256 string,
	progress func(done, total float64, msg string),
) (string, error) {
	// 1. Discover archive size (prefer HEAD; fall back to suffix Range probe).
	archiveSize, fullFallbackResp, err := probeArchiveSizeOrFallback(ctx, client, nupkgURL)
	if err != nil {
		return "", err
	}
	if fullFallbackResp != nil {
		defer fullFallbackResp.Body.Close()
		return extractRuntimeFromFullHTTPStream(ctx, fullFallbackResp, targetDir, spec, expectedSHA256, progress)
	}

	// 2. Fetch ZIP EOCD tail via Range; if server ignores Range and returns 200 OK, stream full archive.
	tailLen := min(archiveSize, int64(zipEOCDTailBytes))
	tailStart := archiveSize - tailLen
	tailReq, err := http.NewRequestWithContext(ctx, http.MethodGet, nupkgURL, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	tailReq.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", tailStart, archiveSize-1))
	tailResp, err := client.Do(tailReq)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	if tailResp.StatusCode == http.StatusOK {
		defer tailResp.Body.Close()
		return extractRuntimeFromFullHTTPStream(ctx, tailResp, targetDir, spec, expectedSHA256, progress)
	}
	if tailResp.StatusCode != http.StatusPartialContent {
		_ = tailResp.Body.Close()
		return "", fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, tailResp.StatusCode)
	}
	tailData, err := io.ReadAll(io.LimitReader(tailResp.Body, zipEOCDTailBytes+1))
	_ = tailResp.Body.Close()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}

	cdOff, cdSize, err := findZIPEOCD(tailData, archiveSize)
	if err != nil {
		return "", err
	}

	// 3. Fetch ZIP Central Directory via Range.
	cdData, err := fetchHTTPRangeBytes(ctx, client, nupkgURL, int64(cdOff), int64(cdOff+cdSize-1), maxZipCentralDirBytes)
	if err != nil {
		return "", err
	}

	wanted := map[string]bool{spec.primaryEntry: true}
	if spec.companionEntry != "" {
		wanted[spec.companionEntry] = true
	}
	entries, err := parseZIPCentralDirectory(cdData, wanted)
	if err != nil {
		return "", err
	}
	primaryEntry, ok := entries[spec.primaryEntry]
	if !ok {
		return "", fmt.Errorf("%w: package missing %s", ErrDownloadFailed, spec.primaryEntry)
	}

	// 4. Extract companion first (if present) then primary library via exact byte ranges,
	// unloading any loaded ONNX Runtime first so Windows does not lock onnxruntime.dll.
	CloseAISession()
	if spec.companionEntry != "" {
		if compEntry, ok := entries[spec.companionEntry]; ok {
			if err := extractZIPRangeEntry(ctx, client, nupkgURL, archiveSize, compEntry, filepath.Join(targetDir, spec.companionName), spec, "", true, nil); err != nil {
				return "", err
			}
		}
	}
	if err := extractZIPRangeEntry(ctx, client, nupkgURL, archiveSize, primaryEntry, filepath.Join(targetDir, spec.primaryName), spec, expectedSHA256, true, progress); err != nil {
		return "", err
	}
	return filepath.Join(targetDir, spec.primaryName), nil
}

func probeArchiveSizeOrFallback(ctx context.Context, client *http.Client, rawURL string) (int64, *http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 && resp.ContentLength >= 22 && resp.ContentLength <= MaxRuntimeArchiveBytes {
			return resp.ContentLength, nil, nil
		}
		if resp.StatusCode >= 400 && resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusNotImplemented {
			return 0, nil, fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
		}
	}

	// Fallback probe: GET first 1 byte with Range to read Content-Range total size (or stream if 200 OK).
	rReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	rReq.Header.Set("Range", "bytes=0-0")
	rResp, err := client.Do(rReq)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	if rResp.StatusCode == http.StatusOK {
		return 0, rResp, nil
	}
	_ = rResp.Body.Close()
	if rResp.StatusCode != http.StatusPartialContent {
		return 0, nil, fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, rResp.StatusCode)
	}
	total, ok := parseContentRangeTotal(rResp.Header.Get("Content-Range"))
	if !ok || total < 22 || total > MaxRuntimeArchiveBytes {
		return 0, nil, fmt.Errorf("%w: invalid Content-Range", ErrDownloadFailed)
	}
	return total, nil, nil
}

func parseContentRangeTotal(header string) (int64, bool) {
	slash := strings.LastIndexByte(header, '/')
	if slash < 0 {
		return 0, false
	}
	totalStr := strings.TrimSpace(header[slash+1:])
	if totalStr == "" || totalStr == "*" {
		return 0, false
	}
	v, err := strconv.ParseInt(totalStr, 10, 64)
	return v, err == nil && v > 0
}

func fetchHTTPRangeBytes(ctx context.Context, client *http.Client, rawURL string, start, end int64, maxBytes int64) ([]byte, error) {
	if start < 0 || end < start || (end-start+1) > maxBytes {
		return nil, fmt.Errorf("%w: invalid range request bounds", ErrDownloadFailed)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("%w: HTTP %d (expected 206 Partial Content)", ErrDownloadFailed, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: range response exceeds limit", ErrDownloadFailed)
	}
	return data, nil
}

func findZIPEOCD(tail []byte, archiveSize int64) (cdOff uint64, cdSize uint64, err error) {
	sig := []byte{0x50, 0x4B, 0x05, 0x06}
	for i := len(tail) - 22; i >= 0; i-- {
		if !bytes.Equal(tail[i:i+4], sig) {
			continue
		}
		commentLen := int(binary.LittleEndian.Uint16(tail[i+20 : i+22]))
		if i+22+commentLen != len(tail) {
			continue
		}
		size := uint64(binary.LittleEndian.Uint32(tail[i+12 : i+16]))
		off := uint64(binary.LittleEndian.Uint32(tail[i+16 : i+20]))
		if size == 0 || size == 0xffffffff || off == 0xffffffff || size > maxZipCentralDirBytes || off+size > uint64(archiveSize) {
			continue
		}
		return off, size, nil
	}
	return 0, 0, fmt.Errorf("%w: ZIP end-of-central-directory not found", ErrDownloadFailed)
}

func parseZIPCentralDirectory(cd []byte, wanted map[string]bool) (map[string]zipCDEntry, error) {
	out := make(map[string]zipCDEntry, len(wanted))
	pos := 0
	for pos+46 <= len(cd) {
		if cd[pos] != 0x50 || cd[pos+1] != 0x4B || cd[pos+2] != 0x01 || cd[pos+3] != 0x02 {
			break
		}
		method := binary.LittleEndian.Uint16(cd[pos+10 : pos+12])
		crc := binary.LittleEndian.Uint32(cd[pos+16 : pos+20])
		compSize := uint64(binary.LittleEndian.Uint32(cd[pos+20 : pos+24]))
		uncompSize := uint64(binary.LittleEndian.Uint32(cd[pos+24 : pos+28]))
		nameLen := int(binary.LittleEndian.Uint16(cd[pos+28 : pos+30]))
		extraLen := int(binary.LittleEndian.Uint16(cd[pos+30 : pos+32]))
		commentLen := int(binary.LittleEndian.Uint16(cd[pos+32 : pos+34]))
		lhOff := uint64(binary.LittleEndian.Uint32(cd[pos+42 : pos+46]))
		next := pos + 46 + nameLen + extraLen + commentLen
		if next > len(cd) {
			return nil, fmt.Errorf("%w: truncated ZIP central directory", ErrDownloadFailed)
		}
		name := string(cd[pos+46 : pos+46+nameLen])
		if wanted[name] {
			out[name] = zipCDEntry{
				name:       name,
				method:     method,
				crc32:      crc,
				compSize:   compSize,
				uncompSize: uncompSize,
				lhOff:      lhOff,
			}
		}
		pos = next
	}
	return out, nil
}

func extractZIPRangeEntry(
	ctx context.Context,
	client *http.Client,
	nupkgURL string,
	archiveSize int64,
	entry zipCDEntry,
	finalPath string,
	spec onnxRuntimeSpec,
	expectedSHA256 string,
	validateMagic bool,
	progress func(done, total float64, msg string),
) error {
	if entry.method != 0 && entry.method != 8 {
		return fmt.Errorf("%w: unsupported ZIP compression method %d", ErrDownloadFailed, entry.method)
	}
	if entry.uncompSize > MaxRuntimeExtractBytes || entry.compSize > MaxRuntimeArchiveBytes {
		return fmt.Errorf("%w: runtime library exceeds size limit", ErrDownloadFailed)
	}
	if entry.lhOff+30 > uint64(archiveSize) {
		return fmt.Errorf("%w: invalid ZIP local file header offset", ErrDownloadFailed)
	}

	// Read exact 30-byte Local File Header (extra_len here may differ from Central Directory).
	lh, err := fetchHTTPRangeBytes(ctx, client, nupkgURL, int64(entry.lhOff), int64(entry.lhOff+29), 30)
	if err != nil {
		return err
	}
	if len(lh) < 30 || lh[0] != 0x50 || lh[1] != 0x4B || lh[2] != 0x03 || lh[3] != 0x04 {
		return fmt.Errorf("%w: invalid ZIP local file header", ErrDownloadFailed)
	}
	lhNameLen := uint64(binary.LittleEndian.Uint16(lh[26:28]))
	lhExtraLen := uint64(binary.LittleEndian.Uint16(lh[28:30]))
	dataStart := entry.lhOff + 30 + lhNameLen + lhExtraLen
	if dataStart+entry.compSize > uint64(archiveSize) {
		return fmt.Errorf("%w: ZIP entry payload exceeds archive bounds", ErrDownloadFailed)
	}

	var body io.ReadCloser
	if entry.compSize == 0 {
		body = io.NopCloser(bytes.NewReader(nil))
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, nupkgURL, nil)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrDownloadFailed, err)
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", dataStart, dataStart+entry.compSize-1))
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrDownloadFailed, err)
		}
		if resp.StatusCode != http.StatusPartialContent {
			_ = resp.Body.Close()
			return fmt.Errorf("%w: HTTP %d (expected 206 Partial Content)", ErrDownloadFailed, resp.StatusCode)
		}
		body = resp.Body
	}
	defer body.Close()

	var reader io.Reader = io.LimitReader(body, int64(entry.compSize))
	if entry.method == 8 {
		fr := flate.NewReader(reader)
		defer fr.Close()
		reader = fr
	}

	return writeVerifiedRuntimeFile(ctx, reader, int64(entry.uncompSize), entry.crc32, true, finalPath, spec, expectedSHA256, validateMagic, progress)
}

func extractRuntimeFromFullHTTPStream(
	ctx context.Context,
	resp *http.Response,
	targetDir string,
	spec onnxRuntimeSpec,
	expectedSHA256 string,
	progress func(done, total float64, msg string),
) (string, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
	}
	tmpZip, err := os.CreateTemp(targetDir, "onnxruntime-*.nupkg.tmp")
	if err != nil {
		return "", err
	}
	tmpZipPath := tmpZip.Name()
	defer func() {
		_ = tmpZip.Close()
		_ = os.Remove(tmpZipPath)
	}()

	limited := io.LimitReader(resp.Body, MaxRuntimeArchiveBytes+1)
	buf := make([]byte, 32*1024)
	var downloaded int64
	var lastEmit time.Time
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := limited.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > MaxRuntimeArchiveBytes {
				return "", fmt.Errorf("%w: runtime archive exceeds size limit", ErrDownloadFailed)
			}
			if _, werr := tmpZip.Write(buf[:n]); werr != nil {
				return "", werr
			}
			if progress != nil && time.Since(lastEmit) >= 100*time.Millisecond {
				lastEmit = time.Now()
				pct := 50.0
				if resp.ContentLength > 0 {
					pct = 10 + 75*(float64(downloaded)/float64(resp.ContentLength))
				}
				progress(min(85, pct), 100, fmt.Sprintf("Downloading ONNX Runtime (%.1f MB)...", float64(downloaded)/(1024*1024)))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("%w: %v", ErrDownloadFailed, rerr)
		}
	}
	if err := tmpZip.Close(); err != nil {
		return "", err
	}

	zr, err := zip.OpenReader(tmpZipPath)
	if err != nil {
		return "", fmt.Errorf("%w: invalid runtime package: %v", ErrDownloadFailed, err)
	}
	defer zr.Close()

	var primaryFile, companionFile *zip.File
	for _, f := range zr.File {
		switch f.Name {
		case spec.primaryEntry:
			primaryFile = f
		case spec.companionEntry:
			if spec.companionEntry != "" {
				companionFile = f
			}
		}
	}
	if primaryFile == nil {
		return "", fmt.Errorf("%w: package missing %s", ErrDownloadFailed, spec.primaryEntry)
	}

	CloseAISession()
	if companionFile != nil {
		crc, oerr := companionFile.Open()
		if oerr != nil {
			return "", fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(oerr.Error()))
		}
		cerr := writeVerifiedRuntimeFile(ctx, crc, int64(companionFile.UncompressedSize64), companionFile.CRC32, true, filepath.Join(targetDir, spec.companionName), spec, "", true, nil)
		_ = crc.Close()
		if cerr != nil {
			return "", cerr
		}
	}

	rc, err := primaryFile.Open()
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(err.Error()))
	}
	finalPath := filepath.Join(targetDir, spec.primaryName)
	err = writeVerifiedRuntimeFile(ctx, rc, int64(primaryFile.UncompressedSize64), primaryFile.CRC32, true, finalPath, spec, expectedSHA256, true, progress)
	_ = rc.Close()
	if err != nil {
		return "", err
	}
	return finalPath, nil
}

func writeVerifiedRuntimeFile(
	ctx context.Context,
	src io.Reader,
	expectedSize int64,
	expectedCRC uint32,
	verifyCRC bool,
	finalPath string,
	spec onnxRuntimeSpec,
	expectedSHA256 string,
	validateMagic bool,
	progress func(done, total float64, msg string),
) error {
	if expectedSize <= 0 || expectedSize > MaxRuntimeExtractBytes {
		return fmt.Errorf("%w: invalid runtime library size", ErrDownloadFailed)
	}
	targetDir := filepath.Dir(finalPath)
	tmp, err := os.CreateTemp(targetDir, filepath.Base(finalPath)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		_ = tmp.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	crcHash := crc32.NewIEEE()
	shaHash := sha256.New()
	limited := io.LimitReader(src, MaxRuntimeExtractBytes+1)
	buf := make([]byte, 32*1024)
	var written int64
	var header [8]byte
	headerLen := 0
	var lastEmit time.Time

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := limited.Read(buf)
		if n > 0 {
			if headerLen < len(header) {
				copied := copy(header[headerLen:], buf[:n])
				headerLen += copied
			}
			written += int64(n)
			if written > MaxRuntimeExtractBytes {
				return fmt.Errorf("%w: extracted runtime exceeds limit", ErrDownloadFailed)
			}
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				return werr
			}
			_, _ = crcHash.Write(buf[:n])
			_, _ = shaHash.Write(buf[:n])
			if progress != nil && time.Since(lastEmit) >= 100*time.Millisecond {
				lastEmit = time.Now()
				pct := 10 + 85*(float64(written)/float64(expectedSize))
				progress(min(95, pct), 100, fmt.Sprintf("Downloading %s (%.1f / %.1f MB)...", spec.primaryName, float64(written)/(1024*1024), float64(expectedSize)/(1024*1024)))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("%w: %v", ErrDownloadFailed, rerr)
		}
	}

	if written != expectedSize {
		return fmt.Errorf("%w: truncated runtime library (%d of %d bytes)", ErrDownloadFailed, written, expectedSize)
	}
	if verifyCRC && crcHash.Sum32() != expectedCRC {
		return fmt.Errorf("%w: runtime CRC mismatch", ErrDownloadFailed)
	}
	if validateMagic && !validSharedLibHeader(header[:headerLen], spec.expectedMagic) {
		return fmt.Errorf("%w: downloaded file is not a valid %s shared library", ErrUnsupportedFormat, spec.expectedMagic)
	}
	if expectedSHA256 != "" {
		got := hex.EncodeToString(shaHash.Sum(nil))
		if !strings.EqualFold(got, expectedSHA256) {
			return ErrChecksumMismatch
		}
	}

	if err := tmp.Chmod(spec.mode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replaceFileAtomic(tmpPath, finalPath); err != nil {
		return err
	}
	cleanupTmp = false
	return nil
}
