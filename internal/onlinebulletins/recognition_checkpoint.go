package onlinebulletins

import (
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
	"time"
)

// A checkpoint is private job-owned evidence, never an API-supplied draft/proof.
type RecognitionCheckpoint struct {
	ReusedFrom     string            `json:"reusedFrom,omitempty"`
	Canonical      CanonicalMetadata `json:"canonical"`
	Page           int               `json:"page"`
	Phase          string            `json:"phase"`
	InputSHA256    string            `json:"inputSha256"`
	ProtocolSHA256 string            `json:"protocolSha256"`
	Deployment     string            `json:"deployment"`
	ModelVersion   string            `json:"modelVersion"`
	Result         RecognitionResult `json:"result"`
	Usage          RecognitionUsage  `json:"usage"`
	TotalUsage     RecognitionUsage  `json:"totalUsage"`
	ErrorCode      string            `json:"errorCode,omitempty"`
}

// RecognitionAttemptPending is private evidence that a provider request may have been sent.
const RecognitionAttemptPending = "recognition_attempt_pending"

const RecognitionJobTimeout = 10 * time.Minute

const RecognitionDeployment = "hhc-bulletin-ai"
const RecognitionModelName = "gpt-6.1-terra"
const AzureRecognitionModelVersion = "2026-10-26"

// ModelVersion identifies the routing policy for checkpoint compatibility.
// Each page records the returned model separately in Usage.Model.
const RecognitionModelVersion = airesponses.RecognitionRoute + "-openai-rolling-azure-" + AzureRecognitionModelVersion

func RecognitionExtractorVersion() string {
	return "azure-bulletin-v1-" + RecognitionProtocolSHA256()[:16]
}

type RecognitionPageEvidence struct {
	SemanticSHA256 string           `json:"semanticSha256"`
	Page           int              `json:"page"`
	InputSHA256    string           `json:"inputSha256"`
	Usage          RecognitionUsage `json:"usage"`
}

type RecognitionEvidence struct {
	ProtocolSHA256 string                    `json:"protocolSha256"`
	Deployment     string                    `json:"deployment"`
	ModelVersion   string                    `json:"modelVersion"`
	SourceSHA256   string                    `json:"sourceSha256"`
	Pages          []RecognitionPageEvidence `json:"pages"`
}

func (manifest LayoutManifest) ValidRecognitionRenderer() bool {
	return (manifest.RendererVersion == "v11" && manifest.RendererArtifactSha256 == RendererV11SHA256) ||
		(manifest.RendererVersion == "v12" && manifest.RendererArtifactSha256 == RendererV12SHA256) ||
		(manifest.RendererVersion == "v13" && manifest.RendererArtifactSha256 == RendererV13SHA256)
}

// A verified page has either two matching blind reads or a repair followed by a blind read.
func (u RecognitionUsage) ValidVerified() bool {
	return (u.Requests == 2 || u.Requests == 4) && u.Model != "" && u.InputTokens >= 0 && u.OutputTokens >= 0 && u.ReasoningTokens >= 0 && u.ReasoningTokens <= u.OutputTokens
}

func ValidRecognitionEvidence(evidence *RecognitionEvidence, document Document) bool {
	if evidence == nil || evidence.ProtocolSHA256 != RecognitionProtocolSHA256() || evidence.Deployment != RecognitionDeployment || evidence.ModelVersion != RecognitionModelVersion || evidence.SourceSHA256 != document.SourceAssetChecksum || !document.LayoutManifest.ValidRecognitionRenderer() || len(evidence.Pages) != document.SourcePageCount {
		return false
	}
	for i, page := range evidence.Pages {
		if page.Page != i+1 || !hashPattern.MatchString(page.InputSHA256) || !hashPattern.MatchString(page.SemanticSHA256) || !page.Usage.ValidVerified() {
			return false
		}
	}
	return true
}
