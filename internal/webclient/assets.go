//go:build !release_web

package webclient

import "embed"

const assetDirectory = "dist"

//go:embed dist
var assets embed.FS
