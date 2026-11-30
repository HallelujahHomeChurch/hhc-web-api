package onlinebulletins

// RendererV12SHA256 binds source-line measurement and the shared paper renderer.
const RendererV12SHA256 = "fec5e93d197c771a9307c0459df4bd24e1f83853a928b2690320657d227322a5"

func UsesTemplateSnapshot(version string) bool {
	switch version {
	case "v9", "v10", "v11", "v12":
		return true
	}
	return false
}

func supportsSourceIllustrations(version string) bool {
	return version == "v11" || version == "v12"
}
