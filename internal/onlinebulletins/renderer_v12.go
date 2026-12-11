package onlinebulletins

// RendererV12SHA256 binds source-line measurement and the shared paper renderer.
const RendererV12SHA256 = "38224a98e081c222e88af0f7c203db23f4fdd18b321a6200f7542f762cd2dce5"

func UsesTemplateSnapshot(version string) bool {
	switch version {
	case "v9", "v10", "v11", "v12", "v13":
		return true
	}
	return false
}

func supportsSourceIllustrations(version string) bool {
	return version == "v11" || supportsSourceLines(version)
}

func supportsSourceLines(version string) bool {
	return version == "v12" || version == "v13"
}
