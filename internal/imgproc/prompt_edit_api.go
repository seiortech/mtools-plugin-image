package imgproc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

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
	pluginapi.LoggerFromContext(ctx).With("component", "prompt").Info("starting API prompt edit", "provider", string(req.Profile.Provider), "host", baseURL.Host)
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

// EncodeFastPNG encodes img as a fast-compression PNG byte slice.
func EncodeFastPNG(img image.Image) ([]byte, error) {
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
	return EncodeFastPNG(m)
}

func buildBinaryMaskPNG(mask []uint8, w, h int) ([]byte, error) {
	m := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		copy(m.Pix[y*m.Stride:y*m.Stride+w], mask[y*w:(y+1)*w])
	}
	return EncodeFastPNG(m)
}

func (e *APIPromptEngine) doBoundedRequest(req *http.Request) (int, []byte, error) {
	log := pluginapi.LoggerFromContext(req.Context()).With("component", "prompt")
	resp, err := e.Client.Do(req)
	if err != nil {
		log.Warn("API prompt request failed", "host", req.URL.Host, "err", pluginapi.RedactString(err.Error()))
		return 0, nil, fmt.Errorf("%w: %s", ErrAIProviderFailed, pluginapi.RedactString(err.Error()))
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, MaxAPIResponseBytes+1))
	if rerr != nil {
		log.Warn("API prompt read failed", "host", req.URL.Host, "status", resp.StatusCode, "err", pluginapi.RedactString(rerr.Error()))
		return resp.StatusCode, nil, fmt.Errorf("%w: %s", ErrAIProviderFailed, pluginapi.RedactString(rerr.Error()))
	}
	if int64(len(body)) > MaxAPIResponseBytes {
		log.Warn("API prompt response exceeded limit", "host", req.URL.Host, "status", resp.StatusCode)
		return resp.StatusCode, nil, fmt.Errorf("%w: response exceeded %d MiB limit", ErrAIProviderFailed, MaxAPIResponseBytes>>20)
	}
	log.Info("API prompt response received", "host", req.URL.Host, "status", resp.StatusCode, "bytes", len(body))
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
