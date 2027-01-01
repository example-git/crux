package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/example-git/crux/internal/version"
	"github.com/stretchr/testify/require"
)

func TestReleaseNames(t *testing.T) {
	require.Equal(t, "crux_1.2.3_Linux_x86_64.tar.gz", archiveName("v1.2.3", "linux", "amd64"))
	require.Equal(t, "crux_1.2.3_Darwin_arm64.tar.gz", archiveName("1.2.3", "darwin", "arm64"))
	require.Equal(t, "crux_1.2.3_Windows_arm64.zip", archiveName("v1.2.3", "windows", "arm64"))
}

func TestWindowsExecutableOnly(t *testing.T) {
	var data, out bytes.Buffer
	w := zip.NewWriter(&data)
	for _, name := range []string{"../crux.exe", "wrapped/crux.exe"} {
		f, err := w.Create(name)
		require.NoError(t, err)
		_, err = io.WriteString(f, name)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	require.NoError(t, extract(io.NewSectionReader(bytes.NewReader(data.Bytes()), 0, int64(data.Len())), "wrapped.zip", &out))
	require.Equal(t, "wrapped/crux.exe", out.String())
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestStageVerifyAndReplace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shutdown helper")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "renamed crux 'app'")
	require.NoError(t, os.WriteFile(target, []byte("old"), 0o755))
	original, err := os.Stat(target)
	require.NoError(t, err)
	m := &Manager{target: target, original: original, repo: "owner/fork"}
	const tag = "v9999.1.0"
	name := archiveName(tag, runtime.GOOS, runtime.GOARCH)
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: strings.TrimSuffix(name, ".tar.gz") + "/crux", Mode: 0o755, Size: 3}))
	_, err = tw.Write([]byte("new"))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	const base = "https://github.com/owner/fork/releases/download/" + tag + "/"
	responses := map[string]string{
		"https://api.github.com/repos/owner/fork/releases/latest": `{"tag_name":"` + tag + `"}`,
	}
	previous := releaseClient.Transport
	t.Cleanup(func() { releaseClient.Transport = previous })
	releaseClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		body, ok := responses[r.URL.String()]
		if !ok {
			return nil, fmt.Errorf("unexpected request: %s", r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	_, err = m.Run(context.Background(), false, true)
	require.NoError(t, err)
	require.Empty(t, m.pending)
	responses[base+name] = data.String()
	responses[base+"checksums.txt"] = "bad  " + name
	_, err = m.Run(context.Background(), false, false)
	require.ErrorContains(t, err, "SHA-256")
	require.Empty(t, m.pending)
	responses[base+"checksums.txt"] = fmt.Sprintf("%x  %s\n", sha256.Sum256(data.Bytes()), name)
	_, err = m.Run(context.Background(), false, false)
	require.NoError(t, err)
	before, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "old", string(before))
	require.NoError(t, m.Finish())
	after, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "new", string(after))
	require.NoDirExists(t, m.pending)
}

func TestCheckOnlyAndIgnoreUntilNextRelease(t *testing.T) {
	t.Setenv("CRUX_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUX_UPDATE_REPO", "owner/fork")
	_, err := New().SetPreferences(true, false)
	require.NoError(t, err)
	m := New()
	require.True(t, m.Checks())
	require.False(t, m.Automatic())
	previous := releaseClient.Transport
	t.Cleanup(func() { releaseClient.Transport = previous })
	tag := "v9999.1.0"
	releaseClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "/repos/owner/fork/releases/latest", r.URL.Path)
		body := fmt.Sprintf(`{"tag_name":%q,"body":"# New features"}`, tag)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	m.targetErr = nil
	result, err := m.RunWithNotes(t.Context(), true, false, Release{})
	require.NoError(t, err)
	require.Equal(t, "# New features", result.Notes)
	require.False(t, result.Staged)
	dir := t.TempDir()
	m.pending, m.staged = dir, result.Release
	require.NoError(t, m.Ignore(tag))
	require.NoDirExists(t, dir)
	require.NoError(t, m.Finish())
	message, err := New().Run(t.Context(), true, false)
	require.NoError(t, err)
	require.Empty(t, message)
	message, err = New().Run(t.Context(), false, true)
	require.NoError(t, err)
	require.Contains(t, message, tag)
	tag = "v9999.2.0"
	message, err = New().Run(t.Context(), true, false)
	require.NoError(t, err)
	require.Contains(t, message, tag)
}

func TestAutomaticPreferencesSeparated(t *testing.T) {
	t.Setenv("CRUX_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUX_UPDATE_REPO", "owner/test")
	oldVersion, oldBuild := version.Version, version.ReleaseBuild
	t.Cleanup(func() { version.Version, version.ReleaseBuild = oldVersion, oldBuild })
	version.Version, version.ReleaseBuild = "1.0.0", true
	m := New()
	require.Equal(t, "owner/test", m.repo)
	require.True(t, m.Checks())
	require.False(t, m.Automatic())
	_, err := m.SetAutomatic(true)
	require.NoError(t, err)
	require.True(t, New().Automatic())
	_, err = m.SetAutomatic(false)
	require.NoError(t, err)
	require.False(t, New().Automatic())
	require.False(t, New().Checks())
	version.Version = "1.1.0-rc.1"
	require.False(t, New().Checks())
	require.False(t, New().Automatic())
	version.Version, version.ReleaseBuild = "1.0.0", false
	require.False(t, New().Checks())
	require.False(t, New().Automatic())
	_, err = New().SetAutomatic(true)
	require.NoError(t, err)
	require.True(t, New().Automatic())
	version.ReleaseBuild = true
	require.False(t, New().Automatic())
}
