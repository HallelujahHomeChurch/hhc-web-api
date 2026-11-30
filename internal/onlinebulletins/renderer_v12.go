package onlinebulletins

// RendererV12SHA256 binds source-line measurement and the shared paper renderer.
const RendererV12SHA256 = "4add7d89bb31d3c6f94b61fb1b2976614db2405690b84411a7a51bb74d94311b"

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
