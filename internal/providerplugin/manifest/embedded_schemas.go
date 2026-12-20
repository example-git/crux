package manifest

import _ "embed"

//go:embed embedded/provider-plugin.schema.json
var embeddedProviderSchemaJSON []byte

//go:embed embedded/provider-preset-plugin.schema.json
var embeddedPresetSchemaJSON []byte

//go:embed embedded/image-provider-plugin.schema.json
var embeddedImageSchemaJSON []byte
