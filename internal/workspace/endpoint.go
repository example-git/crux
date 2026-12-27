package workspace

// EndpointMode identifies the execution backend backing a Workspace.
type EndpointMode string

const (
	EndpointInProcess   EndpointMode = "in-process"
	EndpointLocalDaemon EndpointMode = "local-daemon"
	EndpointRemote      EndpointMode = "remote"
)

// EndpointInfo describes where a workspace is executing.
type EndpointInfo struct {
	Mode             EndpointMode
	ConnectionName   string
	Address          string
	WorkspaceID      string
	ConnectedClients int
}

// EndpointViewProvider is an optional interface implemented by Workspace
// backends so frontends can display the active endpoint without widening the
// core Workspace interface for test stubs.
type EndpointViewProvider interface {
	EndpointInfo() EndpointInfo
}

// EndpointOf returns the EndpointInfo for ws, defaulting to EndpointInProcess
// when ws is nil or does not implement EndpointViewProvider.
func EndpointOf(ws Workspace) EndpointInfo {
	if p, ok := ws.(EndpointViewProvider); ok && p != nil {
		return p.EndpointInfo()
	}
	return EndpointInfo{Mode: EndpointInProcess}
}
