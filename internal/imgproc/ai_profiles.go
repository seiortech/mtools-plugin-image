package imgproc

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

type AIProviderKind string

const (
	AIProviderOpenAI       AIProviderKind = "openai"
	AIProviderGemini       AIProviderKind = "gemini"
	AIProviderBFL          AIProviderKind = "bfl"
	AIProviderOpenAICompat AIProviderKind = "openai_compat"
	AIProviderCloudflare   AIProviderKind = "cloudflare"
	AIProviderLocalSDCPP   AIProviderKind = "local_sdcpp"
)

const (
	MaxCustomAIProfiles    = 64
	aiProfilesFileName     = "ai_profiles.json"
	DefaultAPIProfileID    = "preset:openai:gpt-image-1"
	LocalPresetSD15Inpaint = "sd15_inpaint"
	LocalPresetFluxKontext = "flux_kontext_q4"
)

var profileIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,96}$`)

// HardwareTier describes Minimum or Recommended hardware specs for a local model.
type HardwareTier struct {
	RAMGB   int    `json:"ram_gb"`
	VRAMGB  int    `json:"vram_gb"`
	DiskGB  int    `json:"disk_gb"`
	GPU     string `json:"gpu"`
	EstTime string `json:"est_time"`
}

// LocalHardwareRequirements documents download size, minimum, and recommended specs.
type LocalHardwareRequirements struct {
	DownloadSizeGB float64      `json:"download_size_gb"`
	Minimum        HardwareTier `json:"minimum"`
	Recommended    HardwareTier `json:"recommended"`
	Notes          string       `json:"notes,omitempty"`
}

// AIModelProfile represents a recommended preset or saved custom AI edit model.
type AIModelProfile struct {
	ID             string                     `json:"id"`
	Name           string                     `json:"name"`
	Mode           string                     `json:"mode"` // "api" | "local"
	Provider       AIProviderKind             `json:"provider"`
	BaseURL        string                     `json:"base_url,omitempty"`
	AllowLocalHTTP bool                       `json:"allow_local_http,omitempty"`
	APIKey         string                     `json:"api_key,omitempty"`
	Model          string                     `json:"model,omitempty"`
	LocalPresetID  string                     `json:"local_preset_id,omitempty"`
	ModelPath      string                     `json:"model_path,omitempty"`
	VAEPath        string                     `json:"vae_path,omitempty"`
	ClipLPath      string                     `json:"clip_l_path,omitempty"`
	T5XXLPath      string                     `json:"t5_xxl_path,omitempty"`
	SupportsMask   bool                       `json:"supports_mask"`
	DefaultSteps   int                        `json:"default_steps,omitempty"`
	DefaultCFG     float64                    `json:"default_cfg,omitempty"`
	Recommended    bool                       `json:"recommended,omitempty"`
	BuiltIn        bool                       `json:"built_in,omitempty"`
	LocalReqs      *LocalHardwareRequirements `json:"local_reqs,omitempty"`
}

// String redacts secrets so fmt/log formatting never leaks APIKey.
func (p AIModelProfile) String() string {
	hasKey := strings.TrimSpace(p.APIKey) != ""
	return fmt.Sprintf("AIModelProfile{id=%q name=%q mode=%q provider=%q model=%q hasKey=%v}", p.ID, p.Name, p.Mode, p.Provider, p.Model, hasKey)
}

// EffectiveLocalRequirements returns explicit or dynamically estimated hardware specs.
func (p AIModelProfile) EffectiveLocalRequirements() LocalHardwareRequirements {
	if p.LocalReqs != nil {
		return *p.LocalReqs
	}
	return EstimateCustomLocalRequirements(p.ModelPath)
}

// AIProfileOverride stores user-supplied keys/endpoints/paths for built-in presets.
type AIProfileOverride struct {
	APIKey    string `json:"api_key,omitempty"`
	BaseURL   string `json:"base_url,omitempty"`
	ModelPath string `json:"model_path,omitempty"`
	VAEPath   string `json:"vae_path,omitempty"`
	ClipLPath string `json:"clip_l_path,omitempty"`
	T5XXLPath string `json:"t5_xxl_path,omitempty"`
}

type aiProfileStoreDisk struct {
	Schema            int                          `json:"schema"`
	DefaultProfileID  string                       `json:"default_profile_id,omitempty"`
	ProviderKeys      map[string]string            `json:"provider_keys,omitempty"`
	PresetOverrides   map[string]AIProfileOverride `json:"preset_overrides,omitempty"`
	CustomProfiles    []AIModelProfile             `json:"custom_profiles,omitempty"`
	LocalAcknowledged map[string]bool              `json:"local_acknowledged,omitempty"`
}

// RecommendedAIProfiles returns the curated built-in API and Local presets.
func RecommendedAIProfiles() []AIModelProfile {
	sd15Reqs := &LocalHardwareRequirements{
		DownloadSizeGB: 2.1,
		Minimum: HardwareTier{
			RAMGB:   8,
			VRAMGB:  4,
			DiskGB:  4,
			GPU:     "CPU (slow) or 4 GB VRAM GPU",
			EstTime: "~1–3 min (CPU) / ~15s (GPU)",
		},
		Recommended: HardwareTier{
			RAMGB:   16,
			VRAMGB:  6,
			DiskGB:  6,
			GPU:     "6+ GB VRAM GPU (Vulkan / Metal / CUDA)",
			EstTime: "~5–15 sec",
		},
		Notes: "Best lightweight offline model for masked object replacement and style edits.",
	}
	fluxReqs := &LocalHardwareRequirements{
		DownloadSizeGB: 11.5,
		Minimum: HardwareTier{
			RAMGB:   16,
			VRAMGB:  8,
			DiskGB:  16,
			GPU:     "8 GB VRAM GPU or 16 GB Apple Silicon",
			EstTime: "~45–120 sec",
		},
		Recommended: HardwareTier{
			RAMGB:   32,
			VRAMGB:  12,
			DiskGB:  20,
			GPU:     "12–16+ GB VRAM GPU or 24+ GB Apple Silicon",
			EstTime: "~15–45 sec",
		},
		Notes: "High-precision instruction editing; requires diffusion GGUF + T5-XXL + CLIP-L + VAE.",
	}

	return []AIModelProfile{
		{
			ID:           "preset:openai:gpt-image-1",
			Name:         "OpenAI GPT Image 1 (Recommended)",
			Mode:         "api",
			Provider:     AIProviderOpenAI,
			BaseURL:      "https://api.openai.com/v1",
			Model:        "gpt-image-1",
			SupportsMask: true,
			Recommended:  true,
			BuiltIn:      true,
		},
		{
			ID:           "preset:openai:gpt-image-1-mini",
			Name:         "OpenAI GPT Image 1 Mini (Fast)",
			Mode:         "api",
			Provider:     AIProviderOpenAI,
			BaseURL:      "https://api.openai.com/v1",
			Model:        "gpt-image-1-mini",
			SupportsMask: true,
			Recommended:  true,
			BuiltIn:      true,
		},
		{
			ID:           "preset:gemini:2.5-flash-image",
			Name:         "Google Gemini 2.5 Flash Image",
			Mode:         "api",
			Provider:     AIProviderGemini,
			BaseURL:      "https://generativelanguage.googleapis.com",
			Model:        "gemini-2.5-flash-image",
			SupportsMask: true,
			Recommended:  true,
			BuiltIn:      true,
		},
		{
			ID:            "preset:local:sd15-inpaint",
			Name:          "SD 1.5 Img2Img / Inpaint (Local Light)",
			Mode:          "local",
			Provider:      AIProviderLocalSDCPP,
			Model:         "sd-v1-5-inpainting",
			LocalPresetID: LocalPresetSD15Inpaint,
			SupportsMask:  true,
			DefaultSteps:  20,
			DefaultCFG:    7.5,
			Recommended:   true,
			BuiltIn:       true,
			LocalReqs:     sd15Reqs,
		},
		{
			ID:            "preset:local:flux-kontext-q4",
			Name:          "FLUX.1 Kontext Q4_K_M (Local Pro)",
			Mode:          "local",
			Provider:      AIProviderLocalSDCPP,
			Model:         "flux1-kontext-dev-Q4_K_M",
			LocalPresetID: LocalPresetFluxKontext,
			SupportsMask:  false,
			DefaultSteps:  20,
			DefaultCFG:    1.0,
			Recommended:   true,
			BuiltIn:       true,
			LocalReqs:     fluxReqs,
		},
	}
}

// EstimateCustomLocalRequirements computes Minimum and Recommended specs from a model file size.
func EstimateCustomLocalRequirements(modelPath string) LocalHardwareRequirements {
	sizeGB := 2.0
	if p := strings.TrimSpace(modelPath); p != "" {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			sizeGB = float64(st.Size()) / (1024 * 1024 * 1024)
		}
	}
	minRAM := max(8, int(math.Ceil(sizeGB*2.0)))
	minVRAM := max(4, int(math.Ceil(sizeGB*1.2)))
	minDisk := max(2, int(math.Ceil(sizeGB+2.0)))

	recRAM := max(16, int(math.Ceil(sizeGB*3.0)))
	recVRAM := max(8, int(math.Ceil(sizeGB*1.5)))
	recDisk := max(4, int(math.Ceil(sizeGB+4.0)))

	return LocalHardwareRequirements{
		DownloadSizeGB: 0,
		Minimum: HardwareTier{
			RAMGB:   minRAM,
			VRAMGB:  minVRAM,
			DiskGB:  minDisk,
			GPU:     fmt.Sprintf("CPU (slow) or %d GB VRAM GPU", minVRAM),
			EstTime: "~30s–3 min depending on GPU/CPU",
		},
		Recommended: HardwareTier{
			RAMGB:   recRAM,
			VRAMGB:  recVRAM,
			DiskGB:  recDisk,
			GPU:     fmt.Sprintf("%d+ GB VRAM GPU (Vulkan / Metal / CUDA)", recVRAM),
			EstTime: "~5–30 sec",
		},
		Notes: "Estimated from custom local model size.",
	}
}

// LooksLikeCloudflareWorkersAIURL reports whether rawURL targets Cloudflare Workers AI /ai/run.
func LooksLikeCloudflareWorkersAIURL(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	if lower == "" {
		return false
	}
	return (strings.Contains(lower, "api.cloudflare.com") && strings.Contains(lower, "/ai/run")) ||
		strings.Contains(lower, "/ai/run/@cf/") ||
		strings.Contains(lower, "/ai/run/@hf/")
}

// HasCloudflareAccountPlaceholder reports whether rawURL still contains an unreplaced Account ID placeholder.
func HasCloudflareAccountPlaceholder(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.Contains(lower, "<account_id>") ||
		strings.Contains(lower, "{account_id}") ||
		strings.Contains(lower, "%3caccount_id%3e") ||
		strings.Contains(lower, "%7baccount_id%7d")
}

// IsCloudflareTextToImageModel reports whether the Cloudflare model only supports text-to-image (no image input).
func IsCloudflareTextToImageModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return false
	}
	return !strings.Contains(lower, "flux-2") && !strings.Contains(lower, "img2img") && !strings.Contains(lower, "inpaint")
}

// ValidateAIModelProfile validates profile fields at the persistence/UI boundary.
func ValidateAIModelProfile(p AIModelProfile) error {
	if !profileIDPattern.MatchString(p.ID) {
		return fmt.Errorf("%w: invalid profile ID", ErrInvalidEditOp)
	}
	name := strings.TrimSpace(p.Name)
	if name == "" || len(name) > 80 {
		return fmt.Errorf("%w: profile name must be 1–80 characters", ErrInvalidEditOp)
	}
	switch p.Mode {
	case "api":
		hasFullCFPath := p.Provider == AIProviderCloudflare && strings.Contains(strings.ToLower(p.BaseURL), "/ai/run/@")
		if strings.TrimSpace(p.Model) == "" && !hasFullCFPath {
			return fmt.Errorf("%w: model ID is required", ErrInvalidEditOp)
		}
		if _, err := ValidateEndpointURL(p.BaseURL, p.AllowLocalHTTP); err != nil {
			return err
		}
		if p.Provider == AIProviderCloudflare && !p.BuiltIn && HasCloudflareAccountPlaceholder(p.BaseURL) {
			return fmt.Errorf("%w: replace <ACCOUNT_ID> with your Cloudflare Account ID", ErrInvalidEndpointURL)
		}
		switch p.Provider {
		case AIProviderOpenAI, AIProviderGemini, AIProviderBFL, AIProviderOpenAICompat, AIProviderCloudflare:
		default:
			return fmt.Errorf("%w: unsupported API provider", ErrInvalidEditOp)
		}
	case "local":
		if p.Provider != AIProviderLocalSDCPP {
			return fmt.Errorf("%w: unsupported local provider", ErrInvalidEditOp)
		}
		if !p.BuiltIn {
			mp := strings.TrimSpace(p.ModelPath)
			if mp == "" {
				return fmt.Errorf("%w: model file path is required", ErrInvalidEditOp)
			}
			ext := strings.ToLower(filepath.Ext(mp))
			switch ext {
			case ".gguf", ".safetensors", ".ckpt":
			default:
				return fmt.Errorf("%w: local model must be .gguf, .safetensors, or .ckpt", ErrUnsupportedFormat)
			}
		}
	default:
		return fmt.Errorf("%w: mode must be api or local", ErrInvalidEditOp)
	}
	return nil
}

// AIProfileStore manages recommended + custom AI profiles in <dataDir>/ai_profiles.json (0600).
type AIProfileStore struct {
	mu   sync.RWMutex
	path string
	disk aiProfileStoreDisk
}

// NewAIProfileStore loads (or initializes) ai_profiles.json inside dataDir.
func NewAIProfileStore(dataDir string) *AIProfileStore {
	s := &AIProfileStore{
		disk: aiProfileStoreDisk{
			Schema:            1,
			DefaultProfileID:  DefaultAPIProfileID,
			ProviderKeys:      make(map[string]string),
			PresetOverrides:   make(map[string]AIProfileOverride),
			LocalAcknowledged: make(map[string]bool),
		},
	}
	if strings.TrimSpace(dataDir) != "" {
		s.path = filepath.Join(dataDir, aiProfilesFileName)
		_ = s.loadFromDiskLocked()
	}
	return s
}

func (s *AIProfileStore) loadFromDiskLocked() error {
	if s.path == "" {
		return nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var parsed aiProfileStoreDisk
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	if parsed.ProviderKeys == nil {
		parsed.ProviderKeys = make(map[string]string)
	}
	if parsed.PresetOverrides == nil {
		parsed.PresetOverrides = make(map[string]AIProfileOverride)
	}
	if parsed.LocalAcknowledged == nil {
		parsed.LocalAcknowledged = make(map[string]bool)
	}

	// Hydrate shared provider keys from legacy per-preset overrides when absent.
	if strings.TrimSpace(parsed.ProviderKeys[string(AIProviderOpenAI)]) == "" {
		for _, id := range []string{"preset:openai:gpt-image-1", "preset:openai:gpt-image-1-mini"} {
			if ov, ok := parsed.PresetOverrides[id]; ok && strings.TrimSpace(ov.APIKey) != "" {
				parsed.ProviderKeys[string(AIProviderOpenAI)] = strings.TrimSpace(ov.APIKey)
				break
			}
		}
	}
	if strings.TrimSpace(parsed.ProviderKeys[string(AIProviderGemini)]) == "" {
		if ov, ok := parsed.PresetOverrides["preset:gemini:2.5-flash-image"]; ok && strings.TrimSpace(ov.APIKey) != "" {
			parsed.ProviderKeys[string(AIProviderGemini)] = strings.TrimSpace(ov.APIKey)
		}
	}

	hasCustomID := func(id string) bool {
		for _, cp := range parsed.CustomProfiles {
			if cp.ID == id {
				return true
			}
		}
		return false
	}

	// Migrate user-configured overrides on removed built-in presets into CustomProfiles.
	if ov, ok := parsed.PresetOverrides["preset:cloudflare:flux-2-klein-4b"]; ok {
		hasKey := strings.TrimSpace(ov.APIKey) != ""
		hasCustomURL := strings.TrimSpace(ov.BaseURL) != "" && !HasCloudflareAccountPlaceholder(ov.BaseURL)
		if hasKey || hasCustomURL {
			const migratedID = "migrated-cloudflare-flux-2-klein-4b"
			if !hasCustomID(migratedID) {
				baseURL := strings.TrimSpace(ov.BaseURL)
				if baseURL == "" {
					baseURL = "https://api.cloudflare.com/client/v4/accounts/<ACCOUNT_ID>/ai/run"
				}
				parsed.CustomProfiles = append(parsed.CustomProfiles, AIModelProfile{
					ID:           migratedID,
					Name:         "Cloudflare FLUX.2 Klein 4B",
					Mode:         "api",
					Provider:     AIProviderCloudflare,
					BaseURL:      baseURL,
					APIKey:       strings.TrimSpace(ov.APIKey),
					Model:        "@cf/black-forest-labs/flux-2-klein-4b",
					SupportsMask: false,
				})
			}
			if parsed.DefaultProfileID == "preset:cloudflare:flux-2-klein-4b" {
				parsed.DefaultProfileID = migratedID
			}
		}
		delete(parsed.PresetOverrides, "preset:cloudflare:flux-2-klein-4b")
	}

	if ov, ok := parsed.PresetOverrides["preset:bfl:flux-kontext-pro"]; ok {
		if strings.TrimSpace(ov.APIKey) != "" {
			const migratedID = "migrated-bfl-flux-kontext-pro"
			if !hasCustomID(migratedID) {
				baseURL := strings.TrimSpace(ov.BaseURL)
				if baseURL == "" {
					baseURL = "https://api.bfl.ai"
				}
				parsed.CustomProfiles = append(parsed.CustomProfiles, AIModelProfile{
					ID:           migratedID,
					Name:         "FLUX.1 Kontext Pro (BFL)",
					Mode:         "api",
					Provider:     AIProviderBFL,
					BaseURL:      baseURL,
					APIKey:       strings.TrimSpace(ov.APIKey),
					Model:        "flux-kontext-pro",
					SupportsMask: false,
				})
			}
			if parsed.DefaultProfileID == "preset:bfl:flux-kontext-pro" {
				parsed.DefaultProfileID = migratedID
			}
		}
		delete(parsed.PresetOverrides, "preset:bfl:flux-kontext-pro")
	}

	validDefault := false
	for _, p := range RecommendedAIProfiles() {
		if p.ID == parsed.DefaultProfileID {
			validDefault = true
			break
		}
	}
	if !validDefault && hasCustomID(parsed.DefaultProfileID) {
		validDefault = true
	}
	if !validDefault || parsed.DefaultProfileID == "" {
		parsed.DefaultProfileID = DefaultAPIProfileID
	}
	s.disk = parsed
	return nil
}

func (s *AIProfileStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	s.disk.Schema = 1
	data, err := json.MarshalIndent(s.disk, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.OpenFile(s.path+".tmp", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replaceFileAtomic(tmpPath, s.path); err != nil {
		return err
	}
	_ = os.Chmod(s.path, 0o600)
	cleanup = false
	return nil
}

func (s *AIProfileStore) List() []AIModelProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()

	presets := RecommendedAIProfiles()
	out := make([]AIModelProfile, 0, len(presets)+len(s.disk.CustomProfiles))
	for _, p := range presets {
		if p.Mode == "api" {
			p.APIKey = strings.TrimSpace(s.disk.ProviderKeys[string(p.Provider)])
		}
		if ov, ok := s.disk.PresetOverrides[p.ID]; ok {
			if ov.APIKey != "" && p.APIKey == "" {
				p.APIKey = ov.APIKey
			}
			if ov.BaseURL != "" {
				p.BaseURL = ov.BaseURL
			}
			if ov.ModelPath != "" {
				p.ModelPath = ov.ModelPath
			}
			if ov.VAEPath != "" {
				p.VAEPath = ov.VAEPath
			}
			if ov.ClipLPath != "" {
				p.ClipLPath = ov.ClipLPath
			}
			if ov.T5XXLPath != "" {
				p.T5XXLPath = ov.T5XXLPath
			}
		}
		out = append(out, p)
	}
	for _, cp := range s.disk.CustomProfiles {
		cp.BuiltIn = false
		out = append(out, cp)
	}
	return out
}

func (s *AIProfileStore) Get(id string) (AIModelProfile, bool) {
	for _, p := range s.List() {
		if p.ID == id {
			return p, true
		}
	}
	return AIModelProfile{}, false
}

func (s *AIProfileStore) DefaultProfileID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.disk.DefaultProfileID == "" {
		return DefaultAPIProfileID
	}
	return s.disk.DefaultProfileID
}

func (s *AIProfileStore) SetDefault(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disk.DefaultProfileID = id
	return s.saveLocked()
}

// ProviderKey returns the shared API key configured for a built-in API provider.
func (s *AIProfileStore) ProviderKey(provider AIProviderKind) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if k := strings.TrimSpace(s.disk.ProviderKeys[string(provider)]); k != "" {
		return k
	}
	for _, p := range RecommendedAIProfiles() {
		if p.Mode == "api" && p.Provider == provider {
			if ov, ok := s.disk.PresetOverrides[p.ID]; ok && strings.TrimSpace(ov.APIKey) != "" {
				return strings.TrimSpace(ov.APIKey)
			}
		}
	}
	return ""
}

// SetProviderKey updates or clears the shared API key for a built-in API provider.
func (s *AIProfileStore) SetProviderKey(provider AIProviderKind, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disk.ProviderKeys == nil {
		s.disk.ProviderKeys = make(map[string]string)
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		delete(s.disk.ProviderKeys, string(provider))
	} else {
		s.disk.ProviderKeys[string(provider)] = trimmed
	}
	for _, p := range RecommendedAIProfiles() {
		if p.Mode == "api" && p.Provider == provider {
			if ov, ok := s.disk.PresetOverrides[p.ID]; ok && ov.APIKey != "" {
				ov.APIKey = ""
				s.disk.PresetOverrides[p.ID] = ov
			}
		}
	}
	return s.saveLocked()
}

func (s *AIProfileStore) SetPresetOverride(id string, ov AIProfileOverride) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disk.PresetOverrides == nil {
		s.disk.PresetOverrides = make(map[string]AIProfileOverride)
	}
	s.disk.PresetOverrides[id] = ov
	return s.saveLocked()
}

func (s *AIProfileStore) UpsertCustom(p AIModelProfile) error {
	p.BuiltIn = false
	if err := ValidateAIModelProfile(p); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, cur := range s.disk.CustomProfiles {
		if cur.ID == p.ID {
			s.disk.CustomProfiles[i] = p
			return s.saveLocked()
		}
	}
	if len(s.disk.CustomProfiles) >= MaxCustomAIProfiles {
		return fmt.Errorf("%w: maximum %d custom profiles reached", ErrInvalidEditOp, MaxCustomAIProfiles)
	}
	s.disk.CustomProfiles = append(s.disk.CustomProfiles, p)
	return s.saveLocked()
}

func (s *AIProfileStore) DeleteCustom(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]AIModelProfile, 0, len(s.disk.CustomProfiles))
	found := false
	for _, cur := range s.disk.CustomProfiles {
		if cur.ID == id {
			found = true
			continue
		}
		next = append(next, cur)
	}
	if !found {
		return ErrMissingAIProfile
	}
	s.disk.CustomProfiles = next
	if s.disk.DefaultProfileID == id {
		s.disk.DefaultProfileID = DefaultAPIProfileID
	}
	delete(s.disk.LocalAcknowledged, id)
	return s.saveLocked()
}

func (s *AIProfileStore) IsLocalAcknowledged(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.disk.LocalAcknowledged[id]
}

func (s *AIProfileStore) MarkLocalAcknowledged(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disk.LocalAcknowledged == nil {
		s.disk.LocalAcknowledged = make(map[string]bool)
	}
	s.disk.LocalAcknowledged[id] = true
	return s.saveLocked()
}
