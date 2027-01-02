package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

type ExtractorConfig struct {
	ClassificationEnabled                       bool
	PaperRendererVersion                        string
	AssetWorkload                               AssetWorkloadConfig
	LLMEnabled, PaperSourceLayout               bool
	Enabled                                     bool
	QueueURL, PoisonQueueURL                    string
	DatabaseURL, AssetAPIBaseURL, AzureClientID string
	Timeout                                     time.Duration
	BatchSize, MaxAttempts                      int
}

// LoadExtractor intentionally does not load HTTP-server/Dapr configuration.
// Missing AI credentials leave deterministic extraction enabled for review.
func LoadExtractor() (ExtractorConfig, error) {
	var cfg ExtractorConfig
	var err error
	cfg.Enabled, err = strconv.ParseBool(value("BULLETIN_EXTRACTION_ENABLED", "false"))
	if err != nil {
		return cfg, fmt.Errorf("invalid BULLETIN_EXTRACTION_ENABLED")
	}
	if !cfg.Enabled {
		return cfg, nil
	}
	cfg.LLMEnabled, err = strconv.ParseBool(value("BULLETIN_LLM_EXTRACTION_ENABLED", "false"))
	if err != nil {
		return cfg, fmt.Errorf("invalid BULLETIN_LLM_EXTRACTION_ENABLED")
	}
	cfg.PaperSourceLayout, err = strconv.ParseBool(value("BULLETIN_SOURCE_PAPER_LAYOUT_ENABLED", "false"))
	if err != nil || (cfg.PaperSourceLayout && !cfg.LLMEnabled) {
		return cfg, fmt.Errorf("invalid BULLETIN_SOURCE_PAPER_LAYOUT_ENABLED")
	}
	cfg.PaperRendererVersion, err = sourcePaperRenderer(cfg.PaperSourceLayout)
	if err != nil {
		return cfg, err
	}
	read := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	cfg.DatabaseURL = read("DATABASE_URL")
	cfg.QueueURL, cfg.PoisonQueueURL = read("BULLETIN_EXTRACTION_QUEUE_URL"), read("BULLETIN_EXTRACTION_POISON_QUEUE_URL")
	cfg.AssetAPIBaseURL = read("ASSET_API_BASE_URL")
	cfg.AssetWorkload, err = loadAssetWorkload()
	if err != nil {
		return cfg, err
	}
	cfg.AzureClientID = read("AZURE_CLIENT_ID")
	cfg.ClassificationEnabled = os.Getenv("HHC_AI_CLASSIFICATION_TOKEN") != ""
	if read("AZURE_OPENAI_ENDPOINT") != "" || read("AZURE_OPENAI_API_KEY") != "" || read("CMS_OPENAI_API_KEY") != "" || read("HHC_AI_PDF_TOKEN") != "" {
		return cfg, fmt.Errorf("retired inference settings")
	}
	if cfg.ClassificationEnabled && read("HHC_AI_URL") == "" {
		return cfg, fmt.Errorf("classification requires private inference")
	}
	if cfg.DatabaseURL == "" {
		return cfg, fmt.Errorf("DATABASE_URL is required")
	}
	if uuid.Validate(cfg.AzureClientID) != nil {
		return cfg, fmt.Errorf("AZURE_CLIENT_ID must identify the extractor managed identity")
	}
	parsed, err := url.Parse(cfg.AssetAPIBaseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return cfg, fmt.Errorf("invalid ASSET_API_BASE_URL")
	}
	cfg.Timeout, err = positiveDuration("BULLETIN_EXTRACTION_TIMEOUT", 120*time.Second)
	if err != nil || cfg.Timeout < 40*time.Second || cfg.Timeout > 120*time.Second {
		return cfg, fmt.Errorf("invalid BULLETIN_EXTRACTION_TIMEOUT")
	}
	cfg.BatchSize, err = positiveInt("BULLETIN_EXTRACTION_BATCH_SIZE", 1)
	if err != nil || cfg.BatchSize > 10 {
		return cfg, fmt.Errorf("invalid BULLETIN_EXTRACTION_BATCH_SIZE")
	}
	cfg.MaxAttempts, err = positiveInt("BULLETIN_EXTRACTION_MAX_ATTEMPTS", 3)
	if err != nil || cfg.MaxAttempts > 10 {
		return cfg, fmt.Errorf("invalid BULLETIN_EXTRACTION_MAX_ATTEMPTS")
	}
	if cfg.LLMEnabled && (read("HHC_AI_URL") == "" || read("HHC_AI_RECOGNITION_TOKEN") == "" || cfg.BatchSize != 1) {
		return cfg, fmt.Errorf("recognition requires a private binding and a single-document batch")
	}
	return cfg, nil
}

func sourcePaperRenderer(enabled bool) (string, error) {
	version := value("BULLETIN_SOURCE_PAPER_RENDERER_VERSION", "v12")
	if version != "v12" && (version != "v13" || !enabled) {
		return "", fmt.Errorf("invalid BULLETIN_SOURCE_PAPER_RENDERER_VERSION")
	}
	if !enabled {
		return "", nil
	}
	return version, nil
}
