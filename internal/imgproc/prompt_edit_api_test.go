package imgproc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func makeTestPNGBytes(t *testing.T, w, h int, col color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestNRGBA(w, h int, col color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, col)
		}
	}
	return img
}

func TestValidateEndpointURL(t *testing.T) {
	if _, err := ValidateEndpointURL("https://api.openai.com/v1", false); err != nil {
		t.Fatalf("expected valid HTTPS URL, got %v", err)
	}
	if _, err := ValidateEndpointURL("http://api.openai.com/v1", false); !errors.Is(err, ErrInvalidEndpointURL) {
		t.Fatalf("expected ErrInvalidEndpointURL for HTTP remote, got %v", err)
	}
	if _, err := ValidateEndpointURL("http://127.0.0.1:8188/v1", false); !errors.Is(err, ErrInvalidEndpointURL) {
		t.Fatalf("expected ErrInvalidEndpointURL for loopback without opt-in, got %v", err)
	}
	if _, err := ValidateEndpointURL("http://127.0.0.1:8188/v1", true); err != nil {
		t.Fatalf("expected loopback HTTP allowed with opt-in, got %v", err)
	}
	if _, err := ValidateEndpointURL("http://example.com/v1", true); !errors.Is(err, ErrInvalidEndpointURL) {
		t.Fatalf("expected non-loopback HTTP rejected even with opt-in, got %v", err)
	}
	if _, err := ValidateEndpointURL("https://user:pass@api.openai.com/v1", false); !errors.Is(err, ErrInvalidEndpointURL) {
		t.Fatalf("expected embedded credentials rejected, got %v", err)
	}
}

func TestPromptEditAPIAdapters(t *testing.T) {
	outPNG := makeTestPNGBytes(t, 8, 8, color.NRGBA{R: 20, G: 180, B: 90, A: 255})
	outB64 := base64.StdEncoding.EncodeToString(outPNG)

	t.Run("openai_masked_b64", func(t *testing.T) {
		var gotAuth string
		var gotMaskAlpha0 bool
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Fatalf("ParseMultipartForm: %v", err)
			}
			mf, _, err := r.FormFile("mask")
			if err != nil {
				t.Fatalf("expected mask form file: %v", err)
			}
			defer mf.Close()
			maskImg, err := png.Decode(mf)
			if err != nil {
				t.Fatalf("decode mask: %v", err)
			}
			// Pixel (0,0) had mask=255 (edit) -> OpenAI mask must have alpha=0
			_, _, _, a0 := maskImg.At(0, 0).RGBA()
			// Pixel (7,7) had mask=0 (keep) -> OpenAI mask must have alpha=255
			_, _, _, a7 := maskImg.At(7, 7).RGBA()
			gotMaskAlpha0 = a0 == 0 && a7 == 0xffff

			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{{"b64_json": outB64}},
			})
		}))
		defer srv.Close()

		eng := NewAPIPromptEngine(srv.Client())
		mask := make([]uint8, 64)
		mask[0] = 255
		res, err := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "p1",
				Mode:     "api",
				Provider: AIProviderOpenAI,
				BaseURL:  srv.URL + "/v1",
				APIKey:   "sk-test-123",
				Model:    "gpt-image-1",
			},
			Source: makeTestNRGBA(8, 8, color.NRGBA{R: 200, G: 200, B: 200, A: 255}),
			Mask:   mask,
			Prompt: "make pixel green",
		}, nil)
		if err != nil {
			t.Fatalf("Edit failed: %v", err)
		}
		if gotAuth != "Bearer sk-test-123" || !gotMaskAlpha0 {
			t.Fatalf("auth=%q maskPolarity=%v", gotAuth, gotMaskAlpha0)
		}
		if res.Image.NRGBAAt(0, 0).G != 180 {
			t.Fatalf("unexpected generated pixel: %+v", res.Image.NRGBAAt(0, 0))
		}
	})

	t.Run("gemini_header_and_inlinedata", func(t *testing.T) {
		var gotKeyHeader string
		var gotRawQuery string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotKeyHeader = r.Header.Get("x-goog-api-key")
			gotRawQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{
						"content": map[string]any{
							"parts": []map[string]any{
								{"inlineData": map[string]string{"mimeType": "image/png", "data": outB64}},
							},
						},
					},
				},
			})
		}))
		defer srv.Close()

		eng := NewAPIPromptEngine(srv.Client())
		res, err := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "g1",
				Mode:     "api",
				Provider: AIProviderGemini,
				BaseURL:  srv.URL,
				APIKey:   "AIza-test-secret",
				Model:    "gemini-2.5-flash-image",
			},
			Source: makeTestNRGBA(8, 8, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
			Prompt: "sunset lighting",
		}, nil)
		if err != nil {
			t.Fatalf("Gemini Edit failed: %v", err)
		}
		if gotKeyHeader != "AIza-test-secret" || gotRawQuery != "" {
			t.Fatalf("expected key in header and empty query, got header=%q query=%q", gotKeyHeader, gotRawQuery)
		}
		if res.Image.NRGBAAt(0, 0).G != 180 {
			t.Fatalf("unexpected pixel: %+v", res.Image.NRGBAAt(0, 0))
		}
	})

	t.Run("bfl_submit_poll_and_auth_error_redaction", func(t *testing.T) {
		var polls atomic.Int32
		var srvURL string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/flux-kontext-pro":
				_ = json.NewEncoder(w).Encode(map[string]string{
					"id":          "job-1",
					"polling_url": srvURL + "/poll/job-1",
				})
			case "/poll/job-1":
				if polls.Add(1) == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"status": "Pending"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status": "Ready",
					"result": map[string]string{"sample": srvURL + "/sample.png"},
				})
			case "/sample.png":
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(outPNG)
			case "/v1/images/edits":
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]string{"message": "Invalid token Bearer sk-secret-xyz"},
				})
			}
		}))
		defer srv.Close()
		srvURL = srv.URL

		eng := NewAPIPromptEngine(srv.Client())
		res, err := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "bfl1",
				Mode:     "api",
				Provider: AIProviderBFL,
				BaseURL:  srv.URL,
				APIKey:   "bfl-key-1",
				Model:    "flux-kontext-pro",
			},
			Source: makeTestNRGBA(8, 8, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
			Prompt: "add snow",
		}, nil)
		if err != nil {
			t.Fatalf("BFL Edit failed: %v", err)
		}
		if res.Image.NRGBAAt(0, 0).G != 180 {
			t.Fatalf("unexpected BFL pixel: %+v", res.Image.NRGBAAt(0, 0))
		}

		// Verify 401 classification and secret redaction
		_, authErr := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "oa1",
				Mode:     "api",
				Provider: AIProviderOpenAI,
				BaseURL:  srv.URL + "/v1",
				APIKey:   "sk-secret-xyz",
				Model:    "gpt-image-1",
			},
			Source: makeTestNRGBA(8, 8, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
			Prompt: "test auth",
		}, nil)
		if !errors.Is(authErr, ErrAIProviderAuth) {
			t.Fatalf("expected ErrAIProviderAuth, got %v", authErr)
		}
		if strings.Contains(authErr.Error(), "sk-secret-xyz") {
			t.Fatalf("API key leaked in error: %v", authErr)
		}
	})
}

func TestCloudflareWorkersAIAdapters(t *testing.T) {
	outPNG := makeTestPNGBytes(t, 8, 8, color.NRGBA{R: 30, G: 190, B: 110, A: 255})
	outB64 := base64.StdEncoding.EncodeToString(outPNG)

	t.Run("flux2_klein_multipart_and_512_resize", func(t *testing.T) {
		var gotPath, gotAuth, gotSteps, gotPrompt string
		var gotRefW, gotRefH int
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			if err := r.ParseMultipartForm(8 << 20); err != nil {
				t.Fatalf("ParseMultipartForm: %v", err)
			}
			gotPrompt = r.FormValue("prompt")
			gotSteps = r.FormValue("steps")
			f, _, err := r.FormFile("input_image_0")
			if err != nil {
				t.Fatalf("expected input_image_0: %v", err)
			}
			defer f.Close()
			refImg, err := png.Decode(f)
			if err != nil {
				t.Fatalf("decode input_image_0: %v", err)
			}
			gotRefW = refImg.Bounds().Dx()
			gotRefH = refImg.Bounds().Dy()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"result":  map[string]string{"image": outB64},
			})
		}))
		defer srv.Close()

		eng := NewAPIPromptEngine(srv.Client())
		res, err := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "cf-klein",
				Mode:     "api",
				Provider: AIProviderCloudflare,
				BaseURL:  srv.URL + "/client/v4/accounts/acct123/ai/run",
				APIKey:   "cf-token-abc",
				Model:    "@cf/black-forest-labs/flux-2-klein-4b",
			},
			Source: makeTestNRGBA(800, 600, color.NRGBA{R: 120, G: 120, B: 120, A: 255}),
			Prompt: "neon rain",
			Steps:  20,
		}, nil)
		if err != nil {
			t.Fatalf("Edit failed: %v", err)
		}
		wantPath := "/client/v4/accounts/acct123/ai/run/@cf/black-forest-labs/flux-2-klein-4b"
		if gotPath != wantPath {
			t.Fatalf("got path %q, want %q", gotPath, wantPath)
		}
		if gotAuth != "Bearer cf-token-abc" || gotPrompt != "neon rain" || gotSteps != "" {
			t.Fatalf("auth=%q prompt=%q steps=%q", gotAuth, gotPrompt, gotSteps)
		}
		if gotRefW > 512 || gotRefH > 512 || gotRefW <= 0 || gotRefH <= 0 {
			t.Fatalf("expected input_image_0 <= 512x512, got %dx%d", gotRefW, gotRefH)
		}
		if res.Image.NRGBAAt(0, 0).G != 190 {
			t.Fatalf("unexpected pixel: %+v", res.Image.NRGBAAt(0, 0))
		}
	})

	t.Run("flux2_dev_includes_steps", func(t *testing.T) {
		var gotSteps string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseMultipartForm(8 << 20); err != nil {
				t.Fatalf("ParseMultipartForm: %v", err)
			}
			gotSteps = r.FormValue("steps")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"result":  map[string]string{"image": outB64},
			})
		}))
		defer srv.Close()

		eng := NewAPIPromptEngine(srv.Client())
		_, err := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "cf-dev",
				Mode:     "api",
				Provider: AIProviderCloudflare,
				BaseURL:  srv.URL + "/client/v4/accounts/acct123/ai/run",
				APIKey:   "cf-token-abc",
				Model:    "@cf/black-forest-labs/flux-2-dev",
			},
			Source: makeTestNRGBA(64, 64, color.NRGBA{R: 50, G: 50, B: 50, A: 255}),
			Prompt: "sunset glow",
			Steps:  25,
		}, nil)
		if err != nil {
			t.Fatalf("Edit failed: %v", err)
		}
		if gotSteps != "25" {
			t.Fatalf("expected steps=25, got %q", gotSteps)
		}
	})

	t.Run("flux1_schnell_full_url_json", func(t *testing.T) {
		var gotPath, gotCT string
		var gotSteps int
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotCT = r.Header.Get("Content-Type")
			var body struct {
				Prompt string `json:"prompt"`
				Steps  int    `json:"steps"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode json: %v", err)
			}
			gotSteps = body.Steps
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"result":  map[string]string{"image": outB64},
			})
		}))
		defer srv.Close()

		eng := NewAPIPromptEngine(srv.Client())
		_, err := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "cf-schnell",
				Mode:     "api",
				Provider: AIProviderCloudflare,
				BaseURL:  srv.URL + "/client/v4/accounts/acct123/ai/run/@cf/black-forest-labs/flux-1-schnell",
				APIKey:   "cf-token-abc",
			},
			Source: makeTestNRGBA(64, 64, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
			Prompt: "cyberpunk cafe",
			Steps:  20, // should clamp to 8 for flux-1-schnell
		}, nil)
		if err != nil {
			t.Fatalf("Edit failed: %v", err)
		}
		if gotPath != "/client/v4/accounts/acct123/ai/run/@cf/black-forest-labs/flux-1-schnell" {
			t.Fatalf("unexpected path: %q", gotPath)
		}
		if gotCT != "application/json" || gotSteps != 8 {
			t.Fatalf("ct=%q steps=%d", gotCT, gotSteps)
		}
	})

	t.Run("sd15_inpaint_mask_array_and_binary_png", func(t *testing.T) {
		var gotNumSteps, gotMaskLen int
		var gotImageB64 string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				ImageB64 string `json:"image_b64"`
				Mask     []int  `json:"mask"`
				NumSteps int    `json:"num_steps"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode json: %v", err)
			}
			gotImageB64 = body.ImageB64
			gotMaskLen = len(body.Mask)
			gotNumSteps = body.NumSteps
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(outPNG)
		}))
		defer srv.Close()

		eng := NewAPIPromptEngine(srv.Client())
		mask := make([]uint8, 64)
		mask[0] = 255
		res, err := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "cf-sd15",
				Mode:     "api",
				Provider: AIProviderCloudflare,
				BaseURL:  srv.URL + "/client/v4/accounts/acct123/ai/run",
				APIKey:   "cf-token-abc",
				Model:    "@cf/runwayml/stable-diffusion-v1-5-inpainting",
			},
			Source: makeTestNRGBA(8, 8, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
			Mask:   mask,
			Prompt: "blue sky",
			Steps:  30, // should clamp to 20
		}, nil)
		if err != nil {
			t.Fatalf("Edit failed: %v", err)
		}
		if gotImageB64 == "" || gotMaskLen == 0 || gotNumSteps != 20 {
			t.Fatalf("imageB64Len=%d maskLen=%d numSteps=%d", len(gotImageB64), gotMaskLen, gotNumSteps)
		}
		if res.Image.NRGBAAt(0, 0).G != 190 {
			t.Fatalf("unexpected pixel: %+v", res.Image.NRGBAAt(0, 0))
		}
	})

	t.Run("cloudflare_errors_array_and_redaction", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"errors": []map[string]any{
					{"code": 7000, "message": "Invalid input for Bearer cfut_secret123"},
				},
			})
		}))
		defer srv.Close()

		eng := NewAPIPromptEngine(srv.Client())
		_, err := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "cf-err",
				Mode:     "api",
				Provider: AIProviderCloudflare,
				BaseURL:  srv.URL + "/client/v4/accounts/acct123/ai/run",
				APIKey:   "cfut_secret123",
				Model:    "@cf/black-forest-labs/flux-2-klein-4b",
			},
			Source: makeTestNRGBA(8, 8, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
			Prompt: "test",
		}, nil)
		if !errors.Is(err, ErrAIProviderFailed) {
			t.Fatalf("expected ErrAIProviderFailed, got %v", err)
		}
		if !strings.Contains(err.Error(), "7000") || !strings.Contains(err.Error(), "Invalid input") {
			t.Fatalf("expected Cloudflare error code/message, got %v", err)
		}
		if strings.Contains(err.Error(), "cfut_secret123") {
			t.Fatalf("API token leaked in error: %v", err)
		}
	})

	t.Run("cloudflare_placeholder_rejected", func(t *testing.T) {
		eng := NewAPIPromptEngine(nil)
		_, err := eng.Edit(context.Background(), PromptEditRequest{
			Profile: AIModelProfile{
				ID:       "cf-ph",
				Mode:     "api",
				Provider: AIProviderCloudflare,
				BaseURL:  "https://api.cloudflare.com/client/v4/accounts/<ACCOUNT_ID>/ai/run",
				APIKey:   "cf-token-abc",
				Model:    "@cf/black-forest-labs/flux-2-klein-4b",
			},
			Source: makeTestNRGBA(8, 8, color.NRGBA{R: 10, G: 10, B: 10, A: 255}),
			Prompt: "test",
		}, nil)
		if !errors.Is(err, ErrInvalidEndpointURL) {
			t.Fatalf("expected ErrInvalidEndpointURL, got %v", err)
		}
	})
}
