package imgproc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disintegration/imaging"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	MaxAPIResponseBytes = 32 << 20
	defaultAPITimeout   = 120 * time.Second
)

// ValidateEndpointURL enforces HTTPS (or opt-in loopback HTTP) and rejects credentials.
func ValidateEndpointURL(raw string, allowLocalHTTP bool) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return nil, fmt.Errorf("%w: URL must be 1–2048 characters", ErrInvalidEndpointURL)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidEndpointURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are not allowed", ErrInvalidEndpointURL)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	isLoopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	switch scheme {
	case "https":
		return u, nil
	case "http":
		if allowLocalHTTP && isLoopback {
			return u, nil
		}
		return nil, fmt.Errorf("%w: HTTPS is required (local HTTP requires explicit opt-in for localhost/127.0.0.1)", ErrInvalidEndpointURL)
	default:
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidEndpointURL, scheme)
	}
}

// APIPromptEngine executes prompt edits against OpenAI, Gemini, BFL, or OpenAI-compatible endpoints.
type APIPromptEngine struct {
	Client *http.Client
}

func NewAPIPromptEngine(client *http.Client) *APIPromptEngine {
	if client == nil {
		client = &http.Client{
			Timeout: defaultAPITimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				prev := via[len(via)-1].URL
				if strings.EqualFold(prev.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
					return ErrInvalidEndpointURL
				}
				if !strings.EqualFold(prev.Host, req.URL.Host) {
					req.Header.Del("Authorization")
					req.Header.Del("x-goog-api-key")
					req.Header.Del("x-key")
				}
				return nil
			},
		}
	}
	return &APIPromptEngine{Client: client}
}

func (e *APIPromptEngine) Edit(ctx context.Context, req PromptEditRequest, progress func(done, total float64, msg string)) (PromptEditResult, error) {
	if err := ctx.Err(); err != nil {
		return PromptEditResult{}, err
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return PromptEditResult{}, ErrEmptyPrompt
	}
	baseURL, err := ValidateEndpointURL(req.Profile.BaseURL, req.Profile.AllowLocalHTTP)
	if err != nil {
		return PromptEditResult{}, err
	}
	isLoopback := isLoopbackHost(baseURL.Hostname())
	apiKey := strings.TrimSpace(req.Profile.APIKey)
	if apiKey == "" && !(req.Profile.AllowLocalHTTP && isLoopback) {
		return PromptEditResult{}, ErrMissingAPIKey
	}

	if progress != nil {
		progress(10, 100, fmt.Sprintf("Preparing %s request...", req.Profile.Model))
	}

	switch req.Profile.Provider {
	case AIProviderOpenAI, AIProviderOpenAICompat:
		return e.editOpenAI(ctx, baseURL, apiKey, req, progress)
	case AIProviderGemini:
		return e.editGemini(ctx, baseURL, apiKey, req, progress)
	case AIProviderBFL:
		return e.editBFL(ctx, baseURL, apiKey, req, progress)
	case AIProviderCloudflare:
		return e.editCloudflare(ctx, baseURL, apiKey, req, progress)
	default:
		return PromptEditResult{}, fmt.Errorf("%w: unsupported provider %q", ErrAIProviderFailed, req.Profile.Provider)
	}
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func encodeNRGBAPNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// buildOpenAIMaskPNG converts our mask (255=edit, 0=keep) into OpenAI's RGBA mask
// where transparent pixels (alpha=0) are edited and opaque pixels (alpha=255) are kept.
func buildOpenAIMaskPNG(mask []uint8, w, h int) ([]byte, error) {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := y * m.Stride
		mRow := y * w
		for x := 0; x < w; x++ {
			o := row + x*4
			if mask[mRow+x] > 0 {
				m.Pix[o], m.Pix[o+1], m.Pix[o+2], m.Pix[o+3] = 0, 0, 0, 0
			} else {
				m.Pix[o], m.Pix[o+1], m.Pix[o+2], m.Pix[o+3] = 0, 0, 0, 255
			}
		}
	}
	return encodeNRGBAPNG(m)
}

func buildBinaryMaskPNG(mask []uint8, w, h int) ([]byte, error) {
	m := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		copy(m.Pix[y*m.Stride:y*m.Stride+w], mask[y*w:(y+1)*w])
	}
	return encodeNRGBAPNG(m)
}

func (e *APIPromptEngine) doBoundedRequest(req *http.Request) (int, []byte, error) {
	resp, err := e.Client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s", ErrAIProviderFailed, pluginapi.RedactString(err.Error()))
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, MaxAPIResponseBytes+1))
	if rerr != nil {
		return resp.StatusCode, nil, fmt.Errorf("%w: %s", ErrAIProviderFailed, pluginapi.RedactString(rerr.Error()))
	}
	if int64(len(body)) > MaxAPIResponseBytes {
		return resp.StatusCode, nil, fmt.Errorf("%w: response exceeded %d MiB limit", ErrAIProviderFailed, MaxAPIResponseBytes>>20)
	}
	return resp.StatusCode, body, nil
}

func classifyHTTPError(status int, body []byte) error {
	msg := extractAPIErrorMessage(body)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		if msg != "" {
			return fmt.Errorf("%w: %s", ErrAIProviderAuth, msg)
		}
		return ErrAIProviderAuth
	case http.StatusTooManyRequests:
		if msg != "" {
			return fmt.Errorf("%w: %s", ErrAIProviderRateLimit, msg)
		}
		return ErrAIProviderRateLimit
	default:
		if msg != "" {
			return fmt.Errorf("%w: HTTP %d: %s", ErrAIProviderFailed, status, msg)
		}
		return fmt.Errorf("%w: HTTP %d", ErrAIProviderFailed, status)
	}
}

func extractAPIErrorMessage(body []byte) string {
	var parsed struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Detail  string          `json:"detail"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		if len(parsed.Error) > 0 {
			var errObj struct {
				Message string `json:"message"`
			}
			if json.Unmarshal(parsed.Error, &errObj) == nil && strings.TrimSpace(errObj.Message) != "" {
				return pluginapi.TruncateUTF8(pluginapi.RedactString(errObj.Message), 240)
			}
			var errStr string
			if json.Unmarshal(parsed.Error, &errStr) == nil && strings.TrimSpace(errStr) != "" {
				return pluginapi.TruncateUTF8(pluginapi.RedactString(errStr), 240)
			}
		}
		if strings.TrimSpace(parsed.Message) != "" {
			return pluginapi.TruncateUTF8(pluginapi.RedactString(parsed.Message), 240)
		}
		if strings.TrimSpace(parsed.Detail) != "" {
			return pluginapi.TruncateUTF8(pluginapi.RedactString(parsed.Detail), 240)
		}
		for _, e := range parsed.Errors {
			msg := strings.TrimSpace(e.Message)
			if msg == "" {
				continue
			}
			if e.Code != 0 {
				msg = fmt.Sprintf("%d: %s", e.Code, msg)
			}
			return pluginapi.TruncateUTF8(pluginapi.RedactString(msg), 240)
		}
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed != "" && !strings.HasPrefix(trimmed, "<") && utf8.ValidString(trimmed) {
		return pluginapi.TruncateUTF8(pluginapi.RedactString(trimmed), 240)
	}
	return ""
}

func decodeImageBytesBounded(data []byte) (*image.NRGBA, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid image returned by provider", ErrAIProviderFailed)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxDecodeEdge || cfg.Height > MaxDecodeEdge || int64(cfg.Width)*int64(cfg.Height) > MaxDecodePixels {
		return nil, ErrImageTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: failed to decode provider image", ErrAIProviderFailed)
	}
	return imageToNRGBACopy(img), nil
}

func (e *APIPromptEngine) fetchImageFromURL(ctx context.Context, rawURL string, allowLocal bool) (*image.NRGBA, error) {
	u, err := ValidateEndpointURL(rawURL, allowLocal)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	status, body, err := e.doBoundedRequest(req)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, classifyHTTPError(status, body)
	}
	return decodeImageBytesBounded(body)
}

func (e *APIPromptEngine) editOpenAI(ctx context.Context, baseURL *url.URL, apiKey string, req PromptEditRequest, progress func(done, total float64, msg string)) (PromptEditResult, error) {
	imgBytes, err := encodeNRGBAPNG(req.Source)
	if err != nil {
		return PromptEditResult{}, err
	}

	var bodyBuf bytes.Buffer
	mw := multipart.NewWriter(&bodyBuf)
	_ = mw.WriteField("model", req.Profile.Model)
	_ = mw.WriteField("prompt", req.Prompt)

	iw, err := mw.CreateFormFile("image", "image.png")
	if err != nil {
		return PromptEditResult{}, err
	}
	if _, err := iw.Write(imgBytes); err != nil {
		return PromptEditResult{}, err
	}

	bw, bh := req.Source.Bounds().Dx(), req.Source.Bounds().Dy()
	if len(req.Mask) == bw*bh {
		maskBytes, merr := buildOpenAIMaskPNG(req.Mask, bw, bh)
		if merr != nil {
			return PromptEditResult{}, merr
		}
		fw, ferr := mw.CreateFormFile("mask", "mask.png")
		if ferr != nil {
			return PromptEditResult{}, ferr
		}
		if _, err := fw.Write(maskBytes); err != nil {
			return PromptEditResult{}, err
		}
	}
	if err := mw.Close(); err != nil {
		return PromptEditResult{}, err
	}

	endpoint := strings.TrimRight(baseURL.String(), "/") + "/images/edits"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &bodyBuf)
	if err != nil {
		return PromptEditResult{}, err
	}
	httpReq.Header.Set("Content-Type", mw.FormDataContentType())
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	if progress != nil {
		progress(35, 100, "Waiting for AI response...")
	}
	status, respBody, err := e.doBoundedRequest(httpReq)
	if err != nil {
		return PromptEditResult{}, err
	}
	if status < 200 || status >= 300 {
		return PromptEditResult{}, classifyHTTPError(status, respBody)
	}

	var parsed struct {
		Data []struct {
			B64JSON string `json:"b64_json"`
			URL     string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil || len(parsed.Data) == 0 {
		return PromptEditResult{}, fmt.Errorf("%w: provider returned no image data", ErrAIProviderFailed)
	}
	if progress != nil {
		progress(85, 100, "Decoding generated image...")
	}
	if parsed.Data[0].B64JSON != "" {
		rawImg, derr := base64.StdEncoding.DecodeString(parsed.Data[0].B64JSON)
		if derr != nil {
			return PromptEditResult{}, fmt.Errorf("%w: invalid base64 image", ErrAIProviderFailed)
		}
		nrgba, derr := decodeImageBytesBounded(rawImg)
		if derr != nil {
			return PromptEditResult{}, derr
		}
		return PromptEditResult{Image: nrgba}, nil
	}
	if parsed.Data[0].URL != "" {
		nrgba, ferr := e.fetchImageFromURL(ctx, parsed.Data[0].URL, req.Profile.AllowLocalHTTP)
		if ferr != nil {
			return PromptEditResult{}, ferr
		}
		return PromptEditResult{Image: nrgba}, nil
	}
	return PromptEditResult{}, fmt.Errorf("%w: empty image payload", ErrAIProviderFailed)
}

func (e *APIPromptEngine) editGemini(ctx context.Context, baseURL *url.URL, apiKey string, req PromptEditRequest, progress func(done, total float64, msg string)) (PromptEditResult, error) {
	imgBytes, err := encodeNRGBAPNG(req.Source)
	if err != nil {
		return PromptEditResult{}, err
	}

	promptText := req.Prompt
	parts := []map[string]any{
		{
			"inlineData": map[string]string{
				"mimeType": "image/png",
				"data":     base64.StdEncoding.EncodeToString(imgBytes),
			},
		},
	}

	bw, bh := req.Source.Bounds().Dx(), req.Source.Bounds().Dy()
	if len(req.Mask) == bw*bh {
		maskBytes, merr := buildBinaryMaskPNG(req.Mask, bw, bh)
		if merr != nil {
			return PromptEditResult{}, merr
		}
		parts = append(parts, map[string]any{
			"inlineData": map[string]string{
				"mimeType": "image/png",
				"data":     base64.StdEncoding.EncodeToString(maskBytes),
			},
		})
		promptText = "Use the second image as an edit mask (white = edit, black = keep unchanged). " + promptText
	}
	parts = append(parts, map[string]any{"text": promptText})

	payload := map[string]any{
		"contents": []map[string]any{
			{"parts": parts},
		},
		"generationConfig": map[string]any{
			"responseModalities": []string{"IMAGE", "TEXT"},
		},
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return PromptEditResult{}, err
	}

	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", strings.TrimRight(baseURL.String(), "/"), url.PathEscape(req.Profile.Model))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return PromptEditResult{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("x-goog-api-key", apiKey)
	}

	if progress != nil {
		progress(35, 100, "Waiting for Gemini response...")
	}
	status, respBody, err := e.doBoundedRequest(httpReq)
	if err != nil {
		return PromptEditResult{}, err
	}
	if status < 200 || status >= 300 {
		return PromptEditResult{}, classifyHTTPError(status, respBody)
	}

	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					InlineData *struct {
						MimeType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return PromptEditResult{}, fmt.Errorf("%w: malformed Gemini response", ErrAIProviderFailed)
	}
	for _, c := range parsed.Candidates {
		for _, p := range c.Content.Parts {
			if p.InlineData != nil && p.InlineData.Data != "" {
				rawImg, derr := base64.StdEncoding.DecodeString(p.InlineData.Data)
				if derr != nil {
					return PromptEditResult{}, fmt.Errorf("%w: invalid base64 image", ErrAIProviderFailed)
				}
				nrgba, derr := decodeImageBytesBounded(rawImg)
				if derr != nil {
					return PromptEditResult{}, derr
				}
				return PromptEditResult{Image: nrgba}, nil
			}
		}
	}
	return PromptEditResult{}, fmt.Errorf("%w: Gemini returned no image", ErrAIProviderFailed)
}

func (e *APIPromptEngine) editBFL(ctx context.Context, baseURL *url.URL, apiKey string, req PromptEditRequest, progress func(done, total float64, msg string)) (PromptEditResult, error) {
	imgBytes, err := encodeNRGBAPNG(req.Source)
	if err != nil {
		return PromptEditResult{}, err
	}

	payload := map[string]any{
		"prompt":      req.Prompt,
		"input_image": base64.StdEncoding.EncodeToString(imgBytes),
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return PromptEditResult{}, err
	}

	endpoint := fmt.Sprintf("%s/v1/%s", strings.TrimRight(baseURL.String(), "/"), url.PathEscape(req.Profile.Model))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return PromptEditResult{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("x-key", apiKey)
	}

	if progress != nil {
		progress(25, 100, "Submitting to FLUX Kontext...")
	}
	status, respBody, err := e.doBoundedRequest(httpReq)
	if err != nil {
		return PromptEditResult{}, err
	}
	if status < 200 || status >= 300 {
		return PromptEditResult{}, classifyHTTPError(status, respBody)
	}

	var submitResp struct {
		ID         string `json:"id"`
		PollingURL string `json:"polling_url"`
	}
	if err := json.Unmarshal(respBody, &submitResp); err != nil || submitResp.PollingURL == "" {
		return PromptEditResult{}, fmt.Errorf("%w: missing BFL polling URL", ErrAIProviderFailed)
	}
	pollURL, err := ValidateEndpointURL(submitResp.PollingURL, req.Profile.AllowLocalHTTP)
	if err != nil {
		return PromptEditResult{}, err
	}
	pollHost := strings.ToLower(pollURL.Hostname())
	baseHost := strings.ToLower(baseURL.Hostname())
	if pollHost != baseHost && !strings.HasSuffix(pollHost, ".bfl.ai") && !strings.HasSuffix(pollHost, ".bfl.ml") && pollHost != "bfl.ai" && pollHost != "bfl.ml" {
		return PromptEditResult{}, fmt.Errorf("%w: untrusted BFL polling host", ErrInvalidEndpointURL)
	}

	for attempt := 0; attempt < 90; attempt++ {
		if err := ctx.Err(); err != nil {
			return PromptEditResult{}, err
		}
		if attempt > 0 {
			timer := time.NewTimer(1 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return PromptEditResult{}, ctx.Err()
			case <-timer.C:
			}
		}
		pollReq, err := http.NewRequestWithContext(ctx, http.MethodGet, pollURL.String(), nil)
		if err != nil {
			return PromptEditResult{}, err
		}
		if apiKey != "" {
			pollReq.Header.Set("x-key", apiKey)
		}
		pStatus, pBody, err := e.doBoundedRequest(pollReq)
		if err != nil {
			return PromptEditResult{}, err
		}
		if pStatus < 200 || pStatus >= 300 {
			return PromptEditResult{}, classifyHTTPError(pStatus, pBody)
		}
		var pollResp struct {
			Status string `json:"status"`
			Result struct {
				Sample string `json:"sample"`
			} `json:"result"`
		}
		if err := json.Unmarshal(pBody, &pollResp); err != nil {
			return PromptEditResult{}, fmt.Errorf("%w: malformed BFL poll response", ErrAIProviderFailed)
		}
		switch pollResp.Status {
		case "Ready":
			if pollResp.Result.Sample == "" {
				return PromptEditResult{}, fmt.Errorf("%w: empty BFL result sample", ErrAIProviderFailed)
			}
			if progress != nil {
				progress(85, 100, "Downloading generated image...")
			}
			nrgba, ferr := e.fetchImageFromURL(ctx, pollResp.Result.Sample, req.Profile.AllowLocalHTTP)
			if ferr != nil {
				return PromptEditResult{}, ferr
			}
			return PromptEditResult{Image: nrgba}, nil
		case "Error", "Failed", "Content Moderated", "Request Moderated":
			return PromptEditResult{}, fmt.Errorf("%w: %s", ErrAIProviderFailed, pollResp.Status)
		default:
			if progress != nil {
				progress(min(80, 30+float64(attempt)*2), 100, "Generating...")
			}
		}
	}
	return PromptEditResult{}, fmt.Errorf("%w: generation timed out", ErrAIProviderFailed)
}

func resolveCloudflareEndpoint(baseURL *url.URL, model string) (string, string, error) {
	if HasCloudflareAccountPlaceholder(baseURL.String()) {
		return "", "", fmt.Errorf("%w: replace <ACCOUNT_ID> with your Cloudflare Account ID", ErrInvalidEndpointURL)
	}
	lowerPath := strings.ToLower(baseURL.Path)
	if idx := strings.Index(lowerPath, "/ai/run/@"); idx >= 0 {
		suffix := strings.Trim(baseURL.Path[idx+len("/ai/run/"):], "/")
		return baseURL.String(), suffix, nil
	}
	cleanModel := strings.Trim(strings.TrimSpace(model), "/")
	if cleanModel == "" || strings.ContainsAny(cleanModel, "?#") {
		return "", "", fmt.Errorf("%w: Cloudflare model ID is required (e.g. @cf/black-forest-labs/flux-2-klein-4b)", ErrInvalidEndpointURL)
	}
	segs := strings.Split(cleanModel, "/")
	escaped := make([]string, 0, len(segs))
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", "", fmt.Errorf("%w: invalid Cloudflare model path", ErrInvalidEndpointURL)
		}
		// Keep '@' literal in '@cf' scope while escaping unsafe path characters per segment.
		esc := url.PathEscape(seg)
		if strings.HasPrefix(seg, "@") {
			esc = "@" + url.PathEscape(seg[1:])
		}
		escaped = append(escaped, esc)
	}
	endpoint := strings.TrimRight(baseURL.String(), "/") + "/" + strings.Join(escaped, "/")
	return endpoint, cleanModel, nil
}

func clampCFDim(v, minV, maxV, mult int) int {
	if v < minV {
		v = minV
	}
	if v > maxV {
		v = maxV
	}
	if mult > 1 {
		v = ((v + mult/2) / mult) * mult
		if v < minV {
			v = minV
		}
		if v > maxV {
			v = maxV
		}
	}
	return v
}

func fitSourceAspectDims(w, h, minEdge, maxEdge, mult int) (int, int) {
	if w <= 0 || h <= 0 {
		return minEdge, minEdge
	}
	outW, outH := w, h
	if outW > maxEdge || outH > maxEdge {
		if outW >= outH {
			outH = int(float64(outH) * float64(maxEdge) / float64(outW))
			outW = maxEdge
		} else {
			outW = int(float64(outW) * float64(maxEdge) / float64(outH))
			outH = maxEdge
		}
	}
	return clampCFDim(outW, minEdge, maxEdge, mult), clampCFDim(outH, minEdge, maxEdge, mult)
}

func decodeCloudflareImageResponse(respBody []byte) (*image.NRGBA, error) {
	trimmed := bytes.TrimSpace(respBody)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var parsed struct {
			Success *bool `json:"success"`
			Result  struct {
				Image string `json:"image"`
			} `json:"result"`
		}
		if err := json.Unmarshal(trimmed, &parsed); err != nil {
			return nil, fmt.Errorf("%w: malformed Cloudflare JSON response", ErrAIProviderFailed)
		}
		if parsed.Success != nil && !*parsed.Success {
			return nil, classifyHTTPError(http.StatusBadRequest, trimmed)
		}
		b64 := strings.TrimSpace(parsed.Result.Image)
		if b64 == "" {
			return nil, fmt.Errorf("%w: Cloudflare returned no image data", ErrAIProviderFailed)
		}
		if idx := strings.Index(b64, ";base64,"); idx >= 0 && strings.HasPrefix(strings.ToLower(b64), "data:") {
			b64 = b64[idx+len(";base64,"):]
		}
		rawImg, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			rawImg, err = base64.RawStdEncoding.DecodeString(b64)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid base64 image from Cloudflare", ErrAIProviderFailed)
			}
		}
		return decodeImageBytesBounded(rawImg)
	}
	return decodeImageBytesBounded(respBody)
}

func (e *APIPromptEngine) editCloudflare(ctx context.Context, baseURL *url.URL, apiKey string, req PromptEditRequest, progress func(done, total float64, msg string)) (PromptEditResult, error) {
	endpoint, effectiveModel, err := resolveCloudflareEndpoint(baseURL, req.Profile.Model)
	if err != nil {
		return PromptEditResult{}, err
	}
	lowerModel := strings.ToLower(effectiveModel)
	bw, bh := req.Source.Bounds().Dx(), req.Source.Bounds().Dy()

	var bodyReader io.Reader
	contentType := "application/json"

	switch {
	case strings.Contains(lowerModel, "flux-2"):
		refImg := req.Source
		if bw > 512 || bh > 512 {
			refImg = imaging.Fit(req.Source, 512, 512, imaging.Lanczos)
		}
		imgBytes, encErr := encodeNRGBAPNG(refImg)
		if encErr != nil {
			return PromptEditResult{}, encErr
		}
		outW, outH := fitSourceAspectDims(bw, bh, 256, 1024, 16)

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("prompt", req.Prompt)
		_ = mw.WriteField("width", strconv.Itoa(outW))
		_ = mw.WriteField("height", strconv.Itoa(outH))
		if !strings.Contains(lowerModel, "klein") {
			steps := req.Steps
			if steps <= 0 {
				steps = 20
			}
			_ = mw.WriteField("steps", strconv.Itoa(clampIntLocal(steps, 1, 50)))
		}
		fw, ferr := mw.CreateFormFile("input_image_0", "image.png")
		if ferr != nil {
			return PromptEditResult{}, ferr
		}
		if _, werr := fw.Write(imgBytes); werr != nil {
			return PromptEditResult{}, werr
		}
		if cerr := mw.Close(); cerr != nil {
			return PromptEditResult{}, cerr
		}
		contentType = mw.FormDataContentType()
		bodyReader = &buf

	case strings.Contains(lowerModel, "img2img") || strings.Contains(lowerModel, "inpaint"):
		srcImg := req.Source
		sw, sh := bw, bh
		if bw > 1024 || bh > 1024 {
			sw, sh = fitSourceAspectDims(bw, bh, 256, 1024, 8)
			srcImg = imaging.Resize(req.Source, sw, sh, imaging.Lanczos)
		}
		imgBytes, encErr := encodeNRGBAPNG(srcImg)
		if encErr != nil {
			return PromptEditResult{}, encErr
		}
		strength := req.Strength
		if strength <= 0 {
			strength = 0.75
		} else if strength > 1 {
			strength = 1
		}
		steps := req.Steps
		if steps <= 0 {
			steps = 20
		}
		payload := map[string]any{
			"prompt":    req.Prompt,
			"image_b64": base64.StdEncoding.EncodeToString(imgBytes),
			"strength":  strength,
			"num_steps": clampIntLocal(steps, 1, 20),
		}
		if neg := strings.TrimSpace(req.NegativePrompt); neg != "" {
			payload["negative_prompt"] = neg
		}
		if strings.Contains(lowerModel, "inpaint") && len(req.Mask) == bw*bh {
			maskBytes, merr := buildBinaryMaskPNG(req.Mask, bw, bh)
			if merr != nil {
				return PromptEditResult{}, merr
			}
			if sw != bw || sh != bh {
				if mImg, _, derr := image.Decode(bytes.NewReader(maskBytes)); derr == nil {
					scaledMask := imaging.Resize(mImg, sw, sh, imaging.NearestNeighbor)
					if sb, serr := encodeNRGBAPNG(scaledMask); serr == nil {
						maskBytes = sb
					}
				}
			}
			maskInts := make([]int, len(maskBytes))
			for i, b := range maskBytes {
				maskInts[i] = int(b)
			}
			payload["mask"] = maskInts
		}
		rawJSON, merr := json.Marshal(payload)
		if merr != nil {
			return PromptEditResult{}, merr
		}
		bodyReader = bytes.NewReader(rawJSON)

	default:
		steps := req.Steps
		if strings.Contains(lowerModel, "schnell") {
			if steps <= 0 {
				steps = 4
			}
			steps = clampIntLocal(steps, 1, 8)
		} else {
			if steps <= 0 {
				steps = 20
			}
			steps = clampIntLocal(steps, 1, 20)
		}
		payload := map[string]any{
			"prompt": req.Prompt,
			"steps":  steps,
		}
		if req.Seed > 0 {
			payload["seed"] = req.Seed
		}
		rawJSON, merr := json.Marshal(payload)
		if merr != nil {
			return PromptEditResult{}, merr
		}
		bodyReader = bytes.NewReader(rawJSON)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bodyReader)
	if err != nil {
		return PromptEditResult{}, err
	}
	httpReq.Header.Set("Content-Type", contentType)
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	if progress != nil {
		progress(35, 100, "Waiting for Cloudflare Workers AI...")
	}
	status, respBody, err := e.doBoundedRequest(httpReq)
	if err != nil {
		return PromptEditResult{}, err
	}
	if status < 200 || status >= 300 {
		return PromptEditResult{}, classifyHTTPError(status, respBody)
	}
	if progress != nil {
		progress(85, 100, "Decoding generated image...")
	}
	nrgba, err := decodeCloudflareImageResponse(respBody)
	if err != nil {
		return PromptEditResult{}, err
	}
	return PromptEditResult{Image: nrgba}, nil
}
