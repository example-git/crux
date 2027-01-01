//go:build release_web

package webclient

import "embed"

const assetDirectory = "release-dist"

//go:embed release-dist
var assets embed.FS
