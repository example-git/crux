package agent

import "github.com/example-git/crux/internal/agent/tools"

// compactToolsMaxContext is the largest context window whose model trims
// optional bulky tools from the default active set (they remain re-enableable
// via tool_palette if permitted by operator policy).
const compactToolsMaxContext = 64 * 1024

var compactOmittedTools = []string{
	tools.SourcegraphToolName,
	tools.CallHierarchyToolName,
	tools.DefinitionToolName,
	tools.ReferencesToolName,
	tools.RenameToolName,
	tools.ReplaceSymbolToolName,
	tools.LSPRestartToolName,
	tools.SymbolsToolName,
}

func compactOmittedToolsForModel(m Model) []string {
	window := int64(m.CatalogModel.ContextWindow)
	if window <= 0 || window > compactToolsMaxContext {
		return nil
	}
	return compactOmittedTools
}
