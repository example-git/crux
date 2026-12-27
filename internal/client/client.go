package client

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	stdpath "path"
	"path/filepath"
	"sync"
	"time"

	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/config"
	cruxconnection "github.com/example-git/crux/internal/connection"
	cruxlog "github.com/example-git/crux/internal/log"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/server"
	"github.com/google/uuid"
)

// DummyHost is used to satisfy the http.Client's requirement for a URL.
const DummyHost = "api.crux.localhost"

// Client represents an RPC client connected to a Crux server.
type Client struct {
	h                      *http.Client
	path                   string
	network                string
	addr                   string
	clientID               string
	localRuntimeStore      *config.ConfigStore
	secure                 bool
	tlsConfig              *tls.Config
	authenticationIdentity string
	attachmentMu           sync.RWMutex
	attachments            map[string]proto.WorkspaceAttachment
	presenceMu             sync.Mutex
	presenceGeneration     uint64
	presenceSelections     map[string]CurrentSessionSelection
	channelsMu             sync.Mutex
	channels               map[string]*workspaceChannel
	peerOpenMu             sync.Mutex
	peer                   *peerChannel
	llmExecutorMu          sync.Mutex
	llmExecutor            *agent.ClientLLMExecutor
	workspacePresenceMu    sync.RWMutex
	workspacePresence      map[string]int
	presenceListeners      map[int]func(string, int)
	nextPresenceListenerID int
	retired                bool
}

// DefaultClient creates a new [Client] connected to the default server address.
func DefaultClient(path string) (*Client, error) {
	host, err := server.ParseHostURL(server.DefaultHost())
	if err != nil {
		return nil, err
	}
	return NewClient(path, host.Scheme, host.Host)
}

// NewClient creates a new [Client] connected to the server at the given
// network and address.
func NewClient(path, network, address string) (*Client, error) {
	return newClient(path, network, address, nil)
}

func NewAuthenticatedClient(path string, saved cruxconnection.Connection) (*Client, error) {
	host, err := server.ParseHostURL(saved.Address)
	if err != nil {
		return nil, fmt.Errorf("invalid saved connection address: %w", err)
	}
	if host.Scheme != "tcp" {
		return nil, errors.New("authenticated connections require a TCP address")
	}
	tlsConfig, err := cruxconnection.ClientTLSConfig(saved)
	if err != nil {
		return nil, err
	}
	c, err := newClient(path, host.Scheme, host.Host, tlsConfig)
	if err != nil {
		return nil, err
	}
	// Only public certificate bytes and the exact selected address contribute.
	// The identity survives restart and cannot move a receipt to another server
	// that happens to reuse a workspace ID or the same client certificate.
	identity, _ := json.Marshal([]string{saved.Address, saved.ServerCertificate, saved.Client.Certificate})
	digest := sha256.Sum256(identity)
	c.authenticationIdentity = hex.EncodeToString(digest[:])
	return c, nil
}

// AuthenticationJournalIdentity is immutable captured connection authority.
// Unauthenticated local transports have no durable remote-authentication scope.
func (c *Client) AuthenticationJournalIdentity() string { return c.authenticationIdentity }

func (c *Client) localRuntimeTransport() bool {
	if c == nil || c.secure {
		return false
	}
	switch c.network {
	case "unix", "npipe":
		return true
	case "tcp", "tcp4", "tcp6":
		return server.IsLoopbackHost(&url.URL{Scheme: "tcp", Host: c.addr})
	default:
		return false
	}
}

// SetWorkspaceConnectedClients records the server-reported connected client
// count for workspaceID and notifies any registered listeners outside the lock.
func (c *Client) SetWorkspaceConnectedClients(workspaceID string, count int) {
	if c == nil || workspaceID == "" || count < 0 {
		return
	}
	c.workspacePresenceMu.Lock()
	if c.workspacePresence == nil {
		c.workspacePresence = map[string]int{}
	}
	c.workspacePresence[workspaceID] = count
	listeners := make([]func(string, int), 0, len(c.presenceListeners))
	for _, fn := range c.presenceListeners {
		listeners = append(listeners, fn)
	}
	c.workspacePresenceMu.Unlock()
	for _, fn := range listeners {
		fn(workspaceID, count)
	}
}

// WorkspaceConnectedClients returns the most recently reported connected client
// count for workspaceID.
func (c *Client) WorkspaceConnectedClients(workspaceID string) (int, bool) {
	if c == nil || workspaceID == "" {
		return 0, false
	}
	c.workspacePresenceMu.RLock()
	count, ok := c.workspacePresence[workspaceID]
	c.workspacePresenceMu.RUnlock()
	return count, ok
}

// OnWorkspacePresence registers fn to be called whenever a workspace's
// connected client count changes. The returned function unregisters fn.
func (c *Client) OnWorkspacePresence(fn func(workspaceID string, connectedClients int)) func() {
	if c == nil || fn == nil {
		return func() {}
	}
	c.workspacePresenceMu.Lock()
	if c.presenceListeners == nil {
		c.presenceListeners = map[int]func(string, int){}
	}
	id := c.nextPresenceListenerID
	c.nextPresenceListenerID++
	c.presenceListeners[id] = fn
	c.workspacePresenceMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.workspacePresenceMu.Lock()
			delete(c.presenceListeners, id)
			c.workspacePresenceMu.Unlock()
		})
	}
}

// RemoteAddress returns the TCP endpoint captured when connecting, without IO.
// Local socket transports do not have a remote address to display.
func (c *Client) RemoteAddress() string {
	if c != nil && (c.network == "tcp" || c.network == "tcp4" || c.network == "tcp6") {
		return c.addr
	}
	return ""
}

func newClient(path, network, address string, tlsConfig *tls.Config) (*Client, error) {
	c := new(Client)
	c.path = filepath.Clean(path)
	c.network = network
	c.addr = address
	c.clientID = uuid.New().String()
	c.secure = tlsConfig != nil
	if tlsConfig != nil {
		c.tlsConfig = tlsConfig.Clone()
	}
	p := &http.Protocols{}
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	tr := cruxlog.CloneDefaultHTTPTransport()
	tr.Protocols = p
	tr.DialContext = c.dialer
	tr.TLSClientConfig = tlsConfig
	if c.network == "npipe" || c.network == "unix" {
		tr.DisableCompression = true
	}
	c.h = &http.Client{
		Transport: cruxlog.WrapHTTPTransport(tr),
		Timeout:   0,
	}
	return c, nil
}

// Path returns the client's workspace filesystem path.
func (c *Client) Path() string {
	return c.path
}

// ClientID returns the per-process client ID minted in [NewClient].
// The server uses it as a presence/coordination handle.
func (c *Client) ClientID() string {
	return c.clientID
}

// GetGlobalConfig retrieves the server's configuration.
func (c *Client) GetGlobalConfig(ctx context.Context) (*config.Config, error) {
	var cfg config.Config
	rsp, err := c.get(ctx, "/config", nil, nil)
	if err != nil {
		return nil, err
	}
	defer rsp.Body.Close()
	if err := json.NewDecoder(rsp.Body).Decode(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Client) GetConfigRequirements(ctx context.Context) (proto.ConfigRequirements, error) {
	rsp, err := c.get(ctx, "/config-requirements", nil, nil)
	if err != nil {
		return proto.ConfigRequirements{}, err
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.ConfigRequirements{}, err
	}
	var requirements proto.ConfigRequirements
	if err := json.NewDecoder(rsp.Body).Decode(&requirements); err != nil {
		return proto.ConfigRequirements{}, err
	}
	return requirements, nil
}

// Health checks the server's health status.
func (c *Client) Health(ctx context.Context) error {
	rsp, err := c.get(ctx, "/health", nil, nil)
	if err != nil {
		return err
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("server health check failed: %s", rsp.Status)
	}
	return nil
}

// VersionInfo retrieves the server's version information.
func (c *Client) VersionInfo(ctx context.Context) (*proto.VersionInfo, error) {
	var vi proto.VersionInfo
	rsp, err := c.get(ctx, "version", nil, nil)
	if err != nil {
		return nil, err
	}
	defer rsp.Body.Close()
	if err := json.NewDecoder(rsp.Body).Decode(&vi); err != nil {
		return nil, err
	}
	return &vi, nil
}

// ShutdownServerIfIdle asks the server to shut down, which it grants only
// if it is hosting nothing. There is deliberately no unconditional
// variant: a client only ever wants a server replaced, never other
// sessions killed.
//
// A server that declines because it is in use returns an error wrapping
// [ErrServerBusy]. A server too old to know the command returns
// [ErrUnsupported]; it must be left running, since the shutdown request
// it does understand is unconditional and would take its sessions down.
func (c *Client) ShutdownServerIfIdle(ctx context.Context) error {
	rsp, err := c.post(ctx, "/control", nil, jsonBody(proto.ServerControl{
		Command: proto.ServerControlShutdownIfIdle,
	}), nil)
	if err != nil {
		return err
	}
	defer rsp.Body.Close()
	if rsp.StatusCode == http.StatusOK {
		return nil
	}
	failure := fmt.Errorf("server shutdown failed: %s", rsp.Status)
	switch rsp.StatusCode {
	case http.StatusConflict:
		return fmt.Errorf("%w: %w", ErrServerBusy, failure)
	case http.StatusBadRequest:
		// The only way a well-formed control request is rejected as bad
		// is an unknown command, i.e. a server predating this one.
		return fmt.Errorf("%w: %w", ErrUnsupported, failure)
	}
	return failure
}

// ShutdownServer sends the original, unconditional "shutdown" command.
// It exists for backward compatibility with servers that predate
// [ServerControlShutdownIfIdle]: those servers reject the idle-checked
// variant with [ErrUnsupported], so a client that has already verified
// the server is idle (e.g. via [Client.ListWorkspaces]) can fall back to
// this command to replace an old server.
//
// New servers apply the same idleness check to this command as they do
// to [ServerControlShutdownIfIdle], so it is never more dangerous.
func (c *Client) ShutdownServer(ctx context.Context) error {
	rsp, err := c.post(ctx, "/control", nil, jsonBody(proto.ServerControl{
		Command: proto.ServerControlShutdown,
	}), nil)
	if err != nil {
		return err
	}
	defer rsp.Body.Close()
	if rsp.StatusCode == http.StatusOK {
		return nil
	}
	failure := fmt.Errorf("server shutdown failed: %s", rsp.Status)
	switch rsp.StatusCode {
	case http.StatusConflict:
		return fmt.Errorf("%w: %w", ErrServerBusy, failure)
	}
	return failure
}

// RetireClient tells the server this client has exited, releasing every
// claim it holds on every workspace. It is the client's authoritative
// goodbye: after it returns, the server refuses further workspace
// creates from this client ID, so a create whose response was lost cannot
// leave a workspace nobody can name.
//
// Servers predating the endpoint answer 404, reported as
// [ErrUnsupported] so callers can fall back to releasing by workspace ID.
func (c *Client) RetireClient(ctx context.Context) error {
	defer c.closeWorkspaceChannels(errors.New("client retired"))
	rsp, err := c.delete(ctx, "/clients/"+c.clientID, nil, nil)
	if err != nil {
		return err
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("%w: %w", ErrUnsupported, err)
		}
		return fmt.Errorf("failed to retire client: %w", err)
	}
	return nil
}

// Dial opens a connection to the server using the same scheme-aware
// logic the client uses for its HTTP transport. Exposed so callers can
// reuse the dialer when they need to construct sibling HTTP transports
// (e.g. a readiness probe in the CLI).
func (c *Client) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	return c.dialer(ctx, network, address)
}

func (c *Client) dialer(ctx context.Context, network, address string) (net.Conn, error) {
	d := net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	switch c.network {
	case "npipe":
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return dialPipeContext(ctx, c.addr)
	case "unix":
		conn, err := d.DialContext(ctx, "unix", c.addr)
		if err != nil {
			return nil, err
		}
		if err := verifyUnixPeer(conn, c.addr); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return conn, nil
	default:
		return d.DialContext(ctx, network, address)
	}
}

func (c *Client) get(ctx context.Context, path string, query url.Values, headers http.Header) (*http.Response, error) {
	return c.sendReq(ctx, http.MethodGet, path, query, nil, headers)
}

func (c *Client) post(ctx context.Context, path string, query url.Values, body io.Reader, headers http.Header) (*http.Response, error) {
	return c.sendReq(ctx, http.MethodPost, path, query, body, headers)
}

func (c *Client) delete(ctx context.Context, path string, query url.Values, headers http.Header) (*http.Response, error) {
	return c.sendReq(ctx, http.MethodDelete, path, query, nil, headers)
}

func (c *Client) put(ctx context.Context, path string, query url.Values, body io.Reader, headers http.Header) (*http.Response, error) {
	return c.sendReq(ctx, http.MethodPut, path, query, body, headers)
}

func (c *Client) sendReq(ctx context.Context, method, path string, query url.Values, body io.Reader, headers http.Header) (*http.Response, error) {
	url := (&url.URL{
		Path:     stdpath.Join("/v1", path),
		RawQuery: query.Encode(),
	}).String()
	req, err := c.buildReq(ctx, method, url, body, headers)
	if err != nil {
		return nil, err
	}

	rsp, err := c.h.Do(req)
	if err != nil {
		return nil, err
	}

	return rsp, nil
}

func (c *Client) buildReq(ctx context.Context, method, url string, body io.Reader, headers http.Header) (*http.Request, error) {
	r, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}

	for k, v := range headers {
		r.Header[http.CanonicalHeaderKey(k)] = v
	}

	r.URL.Scheme = "http"
	if c.secure {
		r.URL.Scheme = "https"
	}
	r.URL.Host = c.addr
	if c.network == "npipe" || c.network == "unix" {
		r.Host = DummyHost
	}

	if body != nil && r.Header.Get("Content-Type") == "" {
		r.Header.Set("Content-Type", "text/plain")
	}

	return r, nil
}

// SetLocalRuntimeStore retains owning-client configuration independently of
// redacted server discovery. Set it during startup, before sharing this client.
func (c *Client) SetLocalRuntimeStore(store *config.ConfigStore) { c.localRuntimeStore = store }
func (c *Client) LocalRuntimeStore() *config.ConfigStore         { return c.localRuntimeStore }

func (c *Client) CloseIdleConnections() {
	c.h.CloseIdleConnections()
}
