// Package selfupdate manages updates to the native client, never its workspace server.
package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/version"
	"golang.org/x/mod/semver"
)

// Native is nil in compatibility processes, including in-process adapters.
var Native *Manager

type Manager struct {
	repo, settings, target string
	original               os.FileInfo
	targetErr              error
	windowsEnv             []string
	mu                     sync.Mutex
	auto, started, closed  bool
	cancel                 context.CancelFunc
	done                   chan struct{}
	pending                string
	staged                 Release
	check                  bool
	automaticInstall       bool
}

// New captures the launching user's environment before workspace dotenv loading.
func New() *Manager {
	m := &Manager{repo: version.UpdateRepository}
	if runtime.GOOS == "windows" {
		m.windowsEnv = os.Environ()
	}
	if override, ok := os.LookupEnv("CRUX_UPDATE_REPO"); ok {
		m.repo = override
	}
	file := "automatic-updates"
	v := canonical(version.Version)
	m.check = version.ReleaseBuild && v != "" && semver.Prerelease(v) == ""
	if !m.check {
		file += "-dev"
	}
	m.settings = filepath.Join(config.GlobalWorkspaceDir(), file)
	if data, err := os.ReadFile(m.settings); err == nil {
		mode := strings.TrimSpace(string(data))
		m.auto = mode == "true"
		m.check = m.auto || mode == "check"
	} else if !os.IsNotExist(err) {
		m.auto, m.check = false, false
	}
	m.target, m.original, m.targetErr = resolveTarget(filepath.Base(os.Args[0]))
	return m
}

func resolveTarget(name string) (string, os.FileInfo, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", nil, err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	original, err := os.Stat(exe)
	if err != nil {
		return "", nil, err
	}
	if info, err := os.Stat(path); err != nil || !os.SameFile(original, info) {
		return "", nil, fmt.Errorf("PATH entry %s does not match running executable %s", path, exe)
	}
	return path, original, nil
}

func (m *Manager) Automatic() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.auto
}

func (m *Manager) Checks() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.check
}

func (m *Manager) SetAutomatic(enabled bool) (string, error) {
	return m.SetPreferences(enabled, enabled)
}

func (m *Manager) SetPreferences(check, enabled bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	check = check || enabled
	mode := strconv.FormatBool(enabled)
	if check && !enabled {
		mode = "check"
	}
	if err := os.MkdirAll(filepath.Dir(m.settings), 0o700); err != nil {
		return "", err
	}
	if err := config.AtomicWriteFile(m.settings, []byte(mode+"\n"), 0o600); err != nil {
		return "", err
	}
	m.auto, m.check = enabled, check
	if !enabled && !m.closed && m.automaticInstall {
		if m.cancel != nil {
			m.cancel()
		}
		if m.pending != "" {
			dir := m.pending
			m.pending, m.staged = "", Release{}
			if err := os.RemoveAll(dir); err != nil {
				return "", err
			}
		}
	}
	return fmt.Sprintf("Startup checks: %t · Automatic updates: %t", check, enabled), nil
}

func (m *Manager) ignoredPath() string {
	return m.settings + ".ignored-" + strings.ReplaceAll(strings.ToLower(m.repo), "/", "@")
}

func (m *Manager) Ignore(tag string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || !repositoryName.MatchString(m.repo) || canonical(tag) == "" {
		return errors.New("cannot ignore this release")
	}
	if err := os.MkdirAll(filepath.Dir(m.settings), 0o700); err != nil {
		return err
	}
	if err := config.AtomicWriteFile(m.ignoredPath(), []byte(canonical(tag)), 0o600); err != nil {
		return err
	}
	if m.pending != "" && canonical(m.staged.Tag) == canonical(tag) {
		dir := m.pending
		m.pending, m.staged = "", Release{}
		return os.RemoveAll(dir)
	}
	return nil
}

type Result struct {
	Release
	Message   string
	Staged    bool
	Automatic bool
}

func (m *Manager) Run(ctx context.Context, automatic, checkOnly bool) (string, error) {
	result, err := m.RunWithNotes(ctx, automatic, checkOnly, Release{})
	return result.Message, err
}

// RunWithNotes accepts the exact release previously offered in the client.
func (m *Manager) RunWithNotes(ctx context.Context, automatic, checkOnly bool, selected Release) (Result, error) {
	result := Result{Automatic: automatic}
	message, err := m.run(ctx, automatic, checkOnly, selected, &result)
	result.Message = message
	return result, err
}

func (m *Manager) run(ctx context.Context, automatic, checkOnly bool, selected Release, result *Result) (string, error) {
	m.mu.Lock()
	if automatic {
		checkOnly = !m.auto || m.targetErr != nil
	}
	if m.closed || (automatic && (!m.check || m.started)) {
		m.mu.Unlock()
		return "", nil
	}
	if m.pending != "" {
		result.Release, result.Staged = m.staged, true
		m.mu.Unlock()
		return "Crux " + result.Tag + " staged for installation on exit", nil
	}
	if m.done != nil {
		m.mu.Unlock()
		return "", errors.New("update check already in progress")
	}
	if !checkOnly && m.targetErr != nil {
		m.mu.Unlock()
		return "", m.targetErr
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	m.automaticInstall = automatic
	m.cancel, m.done, m.started = cancel, make(chan struct{}), true
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		close(m.done)
		m.done, m.cancel = nil, nil
		m.mu.Unlock()
	}()
	if selected.Tag == "" {
		var err error
		selected, err = latest(ctx, m.repo)
		if err != nil {
			return "", err
		}
	}
	tag := selected.Tag
	if semver.Compare(canonical(tag), canonical(version.Version)) <= 0 {
		if automatic {
			return "", nil
		}
		return "No newer stable release (latest: " + tag + ")", nil
	}
	if automatic {
		if ignored, err := m.ignored(tag); err != nil || ignored {
			return "", err
		}
	}
	result.Release = selected
	if checkOnly {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return fmt.Sprintf("Crux %s available from %s (current: %s)", tag, m.repo, version.Version), nil
	}
	dir, err := os.MkdirTemp(filepath.Dir(m.target), ".crux-update-")
	if err != nil {
		return "", err
	}
	archive := filepath.Join(dir, "archive")
	if err := download(ctx, m.repo, tag, archive, filepath.Join(dir, "new")); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	os.Remove(archive)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || ctx.Err() != nil || (automatic && !m.auto) {
		os.RemoveAll(dir)
		return "", nil
	}
	m.pending, m.staged = dir, selected
	result.Staged = true
	return "Crux " + tag + " verified; installing on exit", nil
}

func (m *Manager) ignored(tag string) (bool, error) {
	data, err := os.ReadFile(m.ignoredPath())
	if os.IsNotExist(err) {
		return false, nil
	}
	return semver.Compare(canonical(tag), string(data)) <= 0, err
}

// Finish cancels incomplete transfers and hands off only fully verified files.
func (m *Manager) Finish() error {
	m.mu.Lock()
	m.closed = true
	done := m.done
	if done != nil {
		m.cancel()
	}
	m.mu.Unlock()
	if done != nil {
		<-done
	}
	if m.pending == "" {
		return nil
	}
	cleanup := true
	defer func() {
		if cleanup {
			os.RemoveAll(m.pending)
		}
	}()
	if m.automaticInstall {
		if ignored, err := m.ignored(m.staged.Tag); err != nil || ignored {
			return err
		}
	}
	if info, err := os.Stat(m.target); err != nil || !os.SameFile(info, m.original) || info.ModTime() != m.original.ModTime() || info.Size() != m.original.Size() {
		return errors.New("installation changed since startup; skipping update")
	}
	if runtime.GOOS == "windows" {
		err := m.launchWindowsHelper()
		cleanup = err != nil
		return err
	}
	// POSIX can atomically rename over a running executable during shutdown.
	script := filepath.Join(m.pending, "install.sh")
	if err := os.WriteFile(script, []byte("set -eu\n[ \"$1\" -ef ./original ]\nexec /bin/mv -f ./new \"$1\"\n"), 0o600); err != nil {
		return err
	}
	link := filepath.Join(m.pending, "original")
	if err := os.Link(m.target, link); err != nil {
		return err
	}
	if info, err := os.Lstat(link); err != nil || !os.SameFile(info, m.original) {
		return errors.New("installation changed before replacement")
	}
	cmd := exec.CommandContext(context.Background(), "/bin/sh", script, m.target)
	cmd.Dir, cmd.Stderr = m.pending, os.Stderr
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	return cmd.Run()
}

func (m *Manager) launchWindowsHelper() error {
	const helper = `
$ErrorActionPreference = 'Stop'
$dir = $PSScriptRoot
try {
  $hash = (Get-FileHash -LiteralPath $env:CRUX_TARGET).Hash
  Wait-Process -Id $env:CRUX_PARENT -ErrorAction SilentlyContinue
  for ($i=0; $i -lt 60; $i++) {
    if ((Get-FileHash -LiteralPath $env:CRUX_TARGET).Hash -ne $hash) { return }
    try { [IO.File]::Replace((Join-Path $dir 'new'), $env:CRUX_TARGET, (Join-Path $dir 'previous')); return }
    catch [IO.IOException] { Start-Sleep -Milliseconds 500 }
  }
  throw 'Crux executable is still in use'
} finally { Remove-Item -LiteralPath $dir -Recurse -Force }
`
	script := filepath.Join(m.pending, "install.ps1")
	if err := os.WriteFile(script, []byte(helper), 0o600); err != nil {
		return err
	}
	cmd := exec.CommandContext(context.Background(), filepath.Join(os.Getenv("SystemRoot"), "System32/WindowsPowerShell/v1.0/powershell.exe"), "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
	cmd.Env = append(m.windowsEnv, "CRUX_TARGET="+m.target, "CRUX_PARENT="+strconv.Itoa(os.Getpid()))
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
