package connection

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ServerResetSummary reports what [ResetServerState] cleared from the
// connection store.
type ServerResetSummary struct {
	HadServerIdentity      bool
	AuthorizedRemoved      int
	RecordsCleared         int
	RevocationsCleared     int
	ConnectionsCleared     int
	PendingPairingsCleared bool
}

// ProbeResult summarizes reachability and mTLS authorization status for a saved
// remote connection.
type ProbeResult struct {
	Name              string
	Address           string
	Reachable         bool
	Authorized        bool
	Latency           time.Duration
	ServerFingerprint string
	Error             string
}

// Remove deletes a saved client connection from connections.json without
// modifying server identity or authorized client records.
func Remove(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("connection name cannot be empty")
	}
	path, err := filepath.Abs(storePath())
	if err != nil {
		return err
	}
	return updateStoreAt(ctx, path, func(data *store) error {
		if _, exists := data.Connections[name]; !exists {
			return fmt.Errorf("saved connection not found: %s", name)
		}
		pending, _, err := readPendingPairings(path)
		if err != nil {
			return err
		}
		for _, entry := range pending.Entries {
			if pendingReservesName(entry, name) {
				return &PairingPendingError{OperationID: entry.OperationID, Cause: errors.New("connection name is reserved by a pending identity")}
			}
		}
		delete(data.Connections, name)
		return nil
	}, nil)
}

// RemoveMany deletes multiple saved client connections atomically without
// modifying server identity or authorized client records.
func RemoveMany(ctx context.Context, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, errors.New("at least one connection name is required")
	}
	seen := make(map[string]struct{}, len(names))
	targets := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			return nil, errors.New("connection name cannot be empty")
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		targets = append(targets, name)
	}
	sort.Strings(targets)

	path, err := filepath.Abs(storePath())
	if err != nil {
		return nil, err
	}
	err = updateStoreAt(ctx, path, func(data *store) error {
		pending, _, err := readPendingPairings(path)
		if err != nil {
			return err
		}
		for _, name := range targets {
			if _, exists := data.Connections[name]; !exists {
				return fmt.Errorf("saved connection not found: %s", name)
			}
			for _, entry := range pending.Entries {
				if pendingReservesName(entry, name) {
					return &PairingPendingError{OperationID: entry.OperationID, Cause: fmt.Errorf("connection name %q is reserved by a pending identity", name)}
				}
			}
		}
		for _, name := range targets {
			delete(data.Connections, name)
		}
		return nil
	}, nil)
	if err != nil {
		return nil, err
	}
	return targets, nil
}

// RemoveAll deletes every saved client connection atomically without modifying
// server identity or authorized client records.
func RemoveAll(ctx context.Context) ([]string, error) {
	path, err := filepath.Abs(storePath())
	if err != nil {
		return nil, err
	}
	var removed []string
	err = updateStoreAt(ctx, path, func(data *store) error {
		if len(data.Connections) == 0 {
			return nil
		}
		pending, _, err := readPendingPairings(path)
		if err != nil {
			return err
		}
		targets := make([]string, 0, len(data.Connections))
		for name := range data.Connections {
			for _, entry := range pending.Entries {
				if pendingReservesName(entry, name) {
					return &PairingPendingError{OperationID: entry.OperationID, Cause: fmt.Errorf("connection name %q is reserved by a pending identity", name)}
				}
			}
			targets = append(targets, name)
		}
		sort.Strings(targets)
		data.Connections = map[string]Connection{}
		removed = targets
		return nil
	}, nil)
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// ResetServerState clears the server mTLS identity, authorized clients,
// authorization records, and revocation history from connections.json. When
// clearClientConnections is true, saved outbound client connections and any
// pending pairing file are also removed.
func ResetServerState(ctx context.Context, clearClientConnections bool) (ServerResetSummary, error) {
	path, err := filepath.Abs(storePath())
	if err != nil {
		return ServerResetSummary{}, err
	}
	return resetServerStateAt(ctx, path, clearClientConnections)
}

func resetServerStateAt(ctx context.Context, path string, clearClientConnections bool) (ServerResetSummary, error) {
	var summary ServerResetSummary
	var commit authorizationCommit
	if clearClientConnections {
		commit = func(persist func() error) error {
			if err := persist(); err != nil {
				return err
			}
			pendingPath := pendingPairingPath(path)
			if err := os.Remove(pendingPath); err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("remove pending pairings: %w", err)
				}
			} else {
				summary.PendingPairingsCleared = true
			}
			return nil
		}
	}
	err := updateStoreAt(ctx, path, func(data *store) error {
		summary = ServerResetSummary{
			HadServerIdentity:  data.Server != nil,
			AuthorizedRemoved:  len(data.AuthorizedClients),
			RecordsCleared:     len(data.AuthorizationRecords),
			RevocationsCleared: len(data.Revocations),
		}
		data.Server = nil
		data.AuthorizedClients = map[string]string{}
		data.AuthorizationRecords = nil
		data.Revocations = nil
		data.RevocationResolutions = nil
		if clearClientConnections {
			summary.ConnectionsCleared = len(data.Connections)
			data.Connections = map[string]Connection{}
		}
		return nil
	}, commit)
	if err != nil {
		return ServerResetSummary{}, err
	}
	return summary, nil
}

// Rename renames a saved client connection in connections.json.
func Rename(ctx context.Context, oldName, newName string) error {
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if oldName == "" {
		return errors.New("existing connection name cannot be empty")
	}
	if !validPairingName(newName) {
		return errors.New("new connection name must be 1-128 bytes without control characters")
	}
	if oldName == newName {
		return nil
	}
	path, err := filepath.Abs(storePath())
	if err != nil {
		return err
	}
	return updateStoreAt(ctx, path, func(data *store) error {
		entry, exists := data.Connections[oldName]
		if !exists {
			return fmt.Errorf("saved connection not found: %s", oldName)
		}
		if _, taken := data.Connections[newName]; taken {
			return fmt.Errorf("connection already exists: %s", newName)
		}
		pending, _, err := readPendingPairings(path)
		if err != nil {
			return err
		}
		for _, p := range pending.Entries {
			if pendingReservesName(p, newName) {
				return &PairingPendingError{OperationID: p.OperationID, Cause: errors.New("connection name is reserved by a pending identity")}
			}
		}
		entry.Name = newName
		data.Connections[newName] = entry
		delete(data.Connections, oldName)
		return nil
	}, nil)
}

// Probe verifies reachability and mTLS authorization for a single saved
// connection. Errors reaching the server are returned inside ProbeResult.Error
// rather than failing the call; only store or lookup errors return err.
func Probe(ctx context.Context, name string) (ProbeResult, error) {
	conn, exists, err := Get(ctx, strings.TrimSpace(name))
	if err != nil {
		return ProbeResult{}, err
	}
	if !exists {
		return ProbeResult{}, fmt.Errorf("saved connection not found: %s", strings.TrimSpace(name))
	}
	return probeConnection(ctx, conn), nil
}

// ProbeAll checks every saved connection concurrently (bounded) and returns
// results sorted by connection name.
func ProbeAll(ctx context.Context) ([]ProbeResult, error) {
	data, err := load(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(data.Connections))
	for name := range data.Connections {
		names = append(names, name)
	}
	sort.Strings(names)
	results := make([]ProbeResult, len(names))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, name := range names {
		conn := data.Connections[name]
		wg.Add(1)
		go func(idx int, c Connection) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = probeConnection(ctx, c)
		}(i, conn)
	}
	wg.Wait()
	return results, nil
}

func probeConnection(ctx context.Context, conn Connection) ProbeResult {
	res := ProbeResult{
		Name:    conn.Name,
		Address: conn.Address,
	}
	if srvCert, err := parseHistoricalCertificate(conn.ServerCertificate, x509.ExtKeyUsageServerAuth); err == nil {
		res.ServerFingerprint = certificateFingerprint(srvCert)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	start := time.Now()
	_, err := ConfirmAuthorization(probeCtx, conn)
	res.Latency = time.Since(start)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Reachable = true
	res.Authorized = true
	return res
}
