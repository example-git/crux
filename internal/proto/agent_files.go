package proto

// AgentFileEdit identifies one physical definition, including shadowed copies.
type AgentFileEdit struct {
	Scope    string `json:"scope"`
	File     string `json:"file"`
	Revision string `json:"revision"`
	Content  string `json:"content"`
}

type AgentFile struct {
	AgentFileEdit
	Name        string `json:"name"`
	Description string `json:"description"`
	Model       string `json:"model"`
	Problem     string `json:"problem,omitempty"`
	Overridden  bool   `json:"overridden,omitempty"`
}

type AgentFilesRequest struct {
	Edit *AgentFileEdit `json:"edit,omitempty"`
}
