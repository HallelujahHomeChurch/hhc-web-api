package onlinebulletins

import (
	"strings"
	"testing"
)

const previousReservationRecognitionProtocol = "9c22eeba9972ec8f91b068e8541b79ac74a3aaa8fdf964c53bff059f5fd7d4de"
const previousUnresolvedAttributionRecognitionProtocol = "55ed4c94b3babcd8b6aa58a32e400e933d7208846ccfff75a8caf7297b242536"
const previousRetainedSpeakerRecognitionProtocol = "947414155bc9908327c3d0b37499cb0910caa85f1497bba1c01cd67adf66c22d"
const previousSpeakerSourceRecognitionProtocol = "d200ca519fc7e88f6018bfecf6eb176bf9153fc1d256d686f0faac371c788c39"
const previousIndependentColumnsRecognitionProtocol = "edde0a945ebb2364d75dde80d168938840615917302718029284952dcae93852"
const previousOmittedAttributionRecognitionProtocol = "11bb9baa185325193b4c7573dad132f751670f583877e2cc129109e5c601cbc6"
const previousTitleReviewRecognitionProtocol = "6b5eb087364da28046b43e74c2bf3a666f198ae203bf1758e302d1ec9a19bdb5"
const previousVisualTitleRecognitionProtocol = "d792fceb52cbc5e38c6b0deda891b903816176512f29df3be8caca551ddeef22"
const previousVisualFrameRecognitionProtocol = "6f6b070c1e5382092845f837af3cb00571f65dd859b7c10a2cdb0e7afccd2b8f"
const previousBoundaryProofRecognitionProtocol = "c1b17ee39f4b9a94f59d419f280509bb6ba5547242925c23e5ba727cec67b97f"
const previousCrossRunRecognitionProtocol = "04977a9bd562165026901476bcdb8d68f99443c83378dbe40ad21e3dd7e9e23e"
const previousTextSegmentationRecognitionProtocol = "a820a488890e0f879848f71e981f90805b96efceb8ac54a29716268336c75123"
const previousTitleSegmentationRecognitionProtocol = "ead961c427cf7445ab089b06ca653b4f246d379c5a138d4900d7b4456d7f2fb0"
const previousWholeSeparatorRecognitionProtocol = "81029746db5523bb50493fd3eb23e8da91d52ec72e7ad0fa3bf8604b1905d19e"
const previousSeparatorSpaceRecognitionProtocol = "c370a4e7d831b2181ee84e075c6355bdeb51ef697e11e9e6ed961ce3eb751af6"
const previousFirstSpeakerRecognitionProtocol = "17796acd88471e7b99fcf65588edb65cd3a36b2471fec2ddd7cc7bae0b262ec8"
const previousNativeBaselineRecognitionProtocol = "e857e38779a164af9fa0f36dd8e460b317ef0ad8c2b0e618922b126f630e8ecd"
const previousNeighborOwnershipRecognitionProtocol = "6fb2a02cc0efd657f42d3361c1efc0e26255968e1b025fbcc8da09ca3600600a"
const previousAttributionTailRecognitionProtocol = "ed03749aff471fcbbf269a445b421ae2aa133b13011f9fa1dba4190b8f6f3de1"
const previousAttributionSpacingRecognitionProtocol = "b719776bf4614dca0a8b971ac794ee3ba03d175ec4384415fd89097b7bae8211"
const previousSpeakerGeometryRecognitionProtocol = "999af7d70ae817062f05ecfed921135b09ade7db52a9c067da32c74fee99862b"
const previousHeadingCoverageRecognitionProtocol = "1ce9aa6afaafd6e72d9061b6137641d88eca6e55cea41891b092e988adf649ed"
const previousSpeakerBoundaryRecognitionProtocol = "9426a08bafc82337158d3c0f6a28c1b8a1443827dd472aa770f03b7fccb88165"
const previousCompleteAttributionRecognitionProtocol = "4730050a84e37ac3cf9f756b6d51ee529dbd3642e1bb92b38f7b079ba35dbdeb"
const previousAttributionRecognitionProtocol = "c2122ce17a53529b1010dc00f3efa4565731c8639b4da740763c55e33e75172c"
const previousGeometryRecognitionProtocol = "1d81fd39442386ecae5b26eb4707dd3e63469abe336f8fe96d404f71cd7871d9"
const previousNumericRecognitionProtocol = "d2c05af5d0b4e474144f3390fb8831b1f03a64af38354b3067fa6eb3f6436e03"
const previousColumnRecognitionProtocol = "dc9896d33a1cae143fe2ce81c261e7fb114a9bce7352d3d581ff24fc30635ab9"
const previousRangeRecognitionProtocol = "2d693740f52b0729e31240877427fc05a8aab6158ff0022f89c4b2e5cbeeb4ae"
const previousFooterRecognitionProtocol = "e23f90aed36cf85baa542d8274312db17b232815ff2827e0ca4183b05c8958f9"
const splitTitleRecognitionProtocol = "15b2e6e1e73f00b8b00df3736eaf31bf41d1917e91392f9b7f22b47ff4bf3c43"
const previousTitleRecognitionProtocol = "03c7f79be194d551ba30844100536b459068d1959d6bca7b3223888489e53721"
const precedingRecognitionProtocol = "dc009902615182b4b9d91c33c4bcc3f5f3efdeb466eaea43b78ba35cc603f0a6"
const obsoleteRecognitionProtocol = "e660843c5b343f9ffdea65f369f14f59c39785a687448644af9e897eedc60787"

func TestRecognitionProtocolFencesRepairEcho(t *testing.T) {
	t.Logf("recognition protocol=%s", RecognitionProtocolSHA256())
	if RecognitionProtocolSHA256() == obsoleteRecognitionProtocol || RecognitionProtocolSHA256() == precedingRecognitionProtocol || RecognitionProtocolSHA256() == previousTitleRecognitionProtocol || RecognitionProtocolSHA256() == splitTitleRecognitionProtocol || RecognitionProtocolSHA256() == previousFooterRecognitionProtocol || RecognitionProtocolSHA256() == previousRangeRecognitionProtocol || RecognitionProtocolSHA256() == previousColumnRecognitionProtocol || RecognitionProtocolSHA256() == previousNumericRecognitionProtocol || RecognitionProtocolSHA256() == previousGeometryRecognitionProtocol || RecognitionProtocolSHA256() == previousAttributionRecognitionProtocol || RecognitionProtocolSHA256() == previousCompleteAttributionRecognitionProtocol || RecognitionProtocolSHA256() == previousSpeakerBoundaryRecognitionProtocol || RecognitionProtocolSHA256() == previousHeadingCoverageRecognitionProtocol || RecognitionProtocolSHA256() == previousSpeakerGeometryRecognitionProtocol || RecognitionProtocolSHA256() == previousAttributionSpacingRecognitionProtocol || RecognitionProtocolSHA256() == previousAttributionTailRecognitionProtocol || RecognitionProtocolSHA256() == previousNeighborOwnershipRecognitionProtocol || RecognitionProtocolSHA256() == previousNativeBaselineRecognitionProtocol || RecognitionProtocolSHA256() == previousFirstSpeakerRecognitionProtocol || RecognitionProtocolSHA256() == previousSeparatorSpaceRecognitionProtocol || RecognitionProtocolSHA256() == previousWholeSeparatorRecognitionProtocol || RecognitionProtocolSHA256() == previousTitleSegmentationRecognitionProtocol || RecognitionProtocolSHA256() == previousTextSegmentationRecognitionProtocol || RecognitionProtocolSHA256() == previousCrossRunRecognitionProtocol || RecognitionProtocolSHA256() == previousBoundaryProofRecognitionProtocol || RecognitionProtocolSHA256() == previousVisualFrameRecognitionProtocol || RecognitionProtocolSHA256() == previousVisualTitleRecognitionProtocol || RecognitionProtocolSHA256() == previousTitleReviewRecognitionProtocol || RecognitionProtocolSHA256() == previousOmittedAttributionRecognitionProtocol || RecognitionProtocolSHA256() == previousIndependentColumnsRecognitionProtocol || RecognitionProtocolSHA256() == previousSpeakerSourceRecognitionProtocol || RecognitionProtocolSHA256() == previousRetainedSpeakerRecognitionProtocol || RecognitionProtocolSHA256() == previousUnresolvedAttributionRecognitionProtocol || RecognitionProtocolSHA256() == previousReservationRecognitionProtocol {
		t.Errorf("old protocol still current: %s", RecognitionProtocolSHA256())
	}
	doc := validDocument(4)
	doc.LayoutManifest.RendererVersion, doc.LayoutManifest.RendererArtifactSha256 = "v13", RendererV13SHA256
	evidence := &RecognitionEvidence{ProtocolSHA256: RecognitionProtocolSHA256(), Deployment: RecognitionDeployment, ModelVersion: RecognitionModelVersion, SourceSHA256: doc.SourceAssetChecksum}
	for i := 1; i <= 4; i++ {
		evidence.Pages = append(evidence.Pages, RecognitionPageEvidence{Page: i, InputSHA256: strings.Repeat("a", 64), SemanticSHA256: strings.Repeat("b", 64), Usage: RecognitionUsage{Model: RecognitionModelName, Requests: 2}})
	}
	if !ValidRecognitionEvidence(evidence, doc) {
		t.Fatal("legitimate two-read proof rejected")
	}
	for _, requests := range []int{3, 5, 0} {
		evidence.Pages[0].Usage.Requests = requests
		if ValidRecognitionEvidence(evidence, doc) {
			t.Errorf("invalid %d-request receipt accepted", requests)
		}
	}
	evidence.Pages[0].Usage.Requests = 4
	if !ValidRecognitionEvidence(evidence, doc) {
		t.Fatal("legitimate four-read proof rejected")
	}
	for _, old := range []string{obsoleteRecognitionProtocol, precedingRecognitionProtocol, previousTitleRecognitionProtocol, splitTitleRecognitionProtocol, previousFooterRecognitionProtocol, previousRangeRecognitionProtocol, previousColumnRecognitionProtocol, previousNumericRecognitionProtocol, previousGeometryRecognitionProtocol, previousAttributionRecognitionProtocol, previousCompleteAttributionRecognitionProtocol, previousSpeakerBoundaryRecognitionProtocol, previousHeadingCoverageRecognitionProtocol, previousSpeakerGeometryRecognitionProtocol, previousAttributionSpacingRecognitionProtocol, previousAttributionTailRecognitionProtocol, previousNeighborOwnershipRecognitionProtocol, previousNativeBaselineRecognitionProtocol, previousFirstSpeakerRecognitionProtocol, previousSeparatorSpaceRecognitionProtocol, previousWholeSeparatorRecognitionProtocol, previousTitleSegmentationRecognitionProtocol, previousTextSegmentationRecognitionProtocol, previousCrossRunRecognitionProtocol, previousBoundaryProofRecognitionProtocol, previousVisualFrameRecognitionProtocol, previousVisualTitleRecognitionProtocol, previousTitleReviewRecognitionProtocol, previousOmittedAttributionRecognitionProtocol, previousIndependentColumnsRecognitionProtocol, previousSpeakerSourceRecognitionProtocol, previousRetainedSpeakerRecognitionProtocol, previousUnresolvedAttributionRecognitionProtocol, previousReservationRecognitionProtocol} {
		evidence.ProtocolSHA256 = old
		if ValidRecognitionEvidence(evidence, doc) {
			t.Fatal("historical protocol accepted", old)
		}
	}
}
