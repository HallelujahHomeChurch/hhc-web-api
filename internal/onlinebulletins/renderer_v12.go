package onlinebulletins

// RendererV12SHA256 binds source-line measurement and the shared paper renderer.
const RendererV12SHA256 = "415cb3ce4a0d2ad5f106d205d44e3da5c4977c906f602b0872a2f63374a7d060"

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
