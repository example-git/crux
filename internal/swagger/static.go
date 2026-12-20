package swagger

import _ "embed"

//go:embed swagger.json
var specJSON []byte

// SpecJSON returns the embedded OpenAPI/Swagger 2.0 specification JSON.
func SpecJSON() []byte {
	return specJSON
}

// ReadDoc returns the embedded OpenAPI/Swagger 2.0 specification as a string.
func ReadDoc() (string, error) {
	return string(specJSON), nil
}
