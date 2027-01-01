package onlinebulletins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
)

func TestRecognitionRunnerRejectsColdGeometry(t *testing.T) {
	for _, index := range []int{2, 4} {
		for _, kind := range []string{"glyph", "frame", "image"} {
			t.Run(fmt.Sprintf("page=%d/%s", index+1, kind), func(t *testing.T) {
				source, _, results := completeAttributionFixture(t, "～", "two-full")
				page := &source.Pages[index]
				page.Images = append(page.Images, GeometryImage{SHA256: strings.Repeat("c", 64), Box: Box{X: .4, Y: .14, Width: .08, Height: .04}})
				if index == 4 {
					page.Frames = append(page.Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: Box{X: .1, Y: .12, Width: .1, Height: .02}})
					part := page.Texts[0]
					points := []rune(part.Text)
					width := part.Box.Width / float64(len(points))
					for i, point := range points {
						if !unicode.IsSpace(point) {
							page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + width*float64(i), Y: part.Box.Y, Width: width, Height: part.Box.Height}})
						}
					}
				}
				pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
				if err != nil {
					t.Fatal(err)
				}
				input := &pages[index]
				if len(input.Images) != 1 || len(input.Frames) == 0 {
					t.Fatal("missing prepared geometry fixture")
				}
				results[index].Blocks = append(results[index].Blocks, RecognitionBlock{Role: "illustration", Group: "image-fixture", Mode: "visual", ImageIDs: []string{input.Images[0].ID}})
				// Original source binds in assembly; the mutated input below is structurally valid.
				snapshot := ConversionTemplateSettings()
				assets := validDocument(5).LayoutManifest.Assets
				if _, _, err := assembleRecognition(source, pages, results, candidateIssue(), snapshot, assets, "v13"); err != nil {
					t.Fatalf("clean fixture failed assembly: %v", err)
				}
				job := ExtractionJob{Canonical: candidateIssue(), SourceAssetChecksum: source.SourceSHA256, TemplateSnapshot: &snapshot, ExtractorVersion: RecognitionExtractorVersion(), LeaseUntil: time.Now().Add(RecognitionJobTimeout)}
				warm := map[int]RecognitionCheckpoint{}
				var continuation *RecognitionContinuation
				for i, prepared := range pages {
					prepared.Canonical, prepared.Continuation = &job.Canonical.Metadata, continuation
					result := results[i]
					result.Blocks = slices.Clone(result.Blocks)
					var ok bool
					result.SemanticSHA256, ok = recognitionSemanticSHA256(prepared, result)
					if !ok || !validMaterializedRecognition(prepared, result) {
						t.Fatal("invalid warm fixture")
					}
					raw, _ := json.Marshal(prepared)
					digest := sha256.Sum256(raw)
					warm[prepared.Page] = RecognitionCheckpoint{Canonical: job.Canonical.Metadata, Page: prepared.Page, Phase: "verified", InputSHA256: hex.EncodeToString(digest[:]), ProtocolSHA256: RecognitionProtocolSHA256(), Deployment: RecognitionDeployment, ModelVersion: RecognitionModelVersion, Result: result, TotalUsage: RecognitionUsage{Model: RecognitionDeployment, Requests: 2}}
					continuation, err = NextRecognitionContinuation(prepared, result)
					if err != nil {
						t.Fatal(err)
					}
				}
				switch kind {
				case "glyph":
					native := slices.IndexFunc(input.Native, func(n RecognitionText) bool { return len(n.Characters) > 0 })
					if native < 0 {
						t.Fatal("missing prepared glyph")
					}
					part := &input.Native[native]
					glyph := slices.IndexFunc(part.Characters, validBox)
					part.Characters[glyph].Width *= .9
					// Re-materialize affected blocks so only the trusted geometry differs.
					for i := range results[index].Blocks {
						b := &results[index].Blocks[i]
						if b.Mode == "native" {
							b.Text, b.Box, _ = recognitionNativeValue(*input, *b)
						}
					}
				case "frame":
					input.Frames[0].Box.Width *= .9
				case "image":
					input.Images[0].Box.Width *= .9
				}
				if !validRecognitionPage(*input) {
					t.Fatal("mutation must pass structural validation")
				}
				if _, _, err := assembleRecognition(source, pages, results, candidateIssue(), snapshot, assets, "v13"); err == nil {
					t.Fatal("assembly accepted mutated geometry")
				}
				calls := 0
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					var request struct {
						Input []struct {
							Content []struct{ Text string } `json:"content"`
						} `json:"input"`
					}
					var body struct{ Page int }
					if json.NewDecoder(r.Body).Decode(&request) != nil || json.Unmarshal([]byte(strings.TrimPrefix(request.Input[0].Content[0].Text, "SOURCE DATA:\n")), &body) != nil || body.Page < 1 || body.Page > len(pages) {
						t.Error("invalid simulated page request")
						return
					}
					proposal := results[body.Page-1]
					proposal.Blocks = slices.Clone(proposal.Blocks)
					for i := range proposal.Blocks {
						proposal.Blocks[i].Text, proposal.Blocks[i].Box = "", Box{}
					}
					response := recognitionResponse(proposal)
					response["model"] = RecognitionDeployment
					json.NewEncoder(w).Encode(response)
				}))
				defer server.Close()
				client, err := NewAzureExtractor(server.URL, RecognitionDeployment, "key", "", server.Client())
				if err != nil {
					t.Fatal(err)
				}
				for _, cached := range []bool{false, true} {
					stored := map[int]RecognitionCheckpoint{}
					if cached {
						stored = warm
					}
					pageCount, before := len(stored), calls
					store := &progressRecognitionStore{recognitionMemoryStore: recognitionMemoryStore{pages: stored}}
					runner := RecognitionRunner{Client: client, Store: store, Assets: assets, RendererVersion: "v13"}
					_, _, err = runner.Run(t.Context(), job, source, pages, nil)
					if err == nil || calls != before || store.loads != 0 || store.attempts != 0 || len(store.pages) != pageCount || len(store.events) != 0 {
						t.Errorf("invalid geometry cached=%t: requests=%d reads=%d writes=%d pages=%d/%d progress=%v err=%v", cached, calls-before, store.loads, store.attempts, len(store.pages), pageCount, store.events, err)
					}
				}
			})
		}
	}
}
