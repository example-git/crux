package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strings"

	"golang.org/x/mod/semver"
)

var repositoryName = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)

func canonical(tag string) string {
	return semver.Canonical("v" + strings.TrimPrefix(tag, "v"))
}

func archiveName(tag, system, arch string) string {
	if arch == "amd64" {
		arch = "x86_64"
	}
	ext := ".tar.gz"
	if system == "windows" {
		ext = ".zip"
	}
	return "crux_" + strings.TrimPrefix(tag, "v") + "_" + strings.ToUpper(system[:1]) + system[1:] + "_" + arch + ext
}

var releaseClient = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) >= 10 {
			return errors.New("invalid release redirect")
		}
		return nil
	},
}

// A workspace .env must not supply the trust store for executable downloads.
var certFile, certDir = os.Getenv("SSL_CERT_FILE"), os.Getenv("SSL_CERT_DIR")

func fetch(ctx context.Context, url string, dst io.Writer, limit int64) error {
	if os.Getenv("SSL_CERT_FILE") != certFile || os.Getenv("SSL_CERT_DIR") != certDir {
		return errors.New("certificate environment changed after startup; cannot verify release source")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := releaseClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	return copyLimited(dst, resp.Body, limit)
}

func copyLimited(dst io.Writer, src io.Reader, limit int64) error {
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if n > limit {
		return errors.New("release file exceeds size limit")
	}
	return err
}

type Release struct {
	Tag   string `json:"tag_name"`
	Notes string `json:"body"`
}

func latest(ctx context.Context, repo string) (Release, error) {
	if !repositoryName.MatchString(repo) {
		return Release{}, errors.New("update repository must be a GitHub owner/repository")
	}
	var body strings.Builder
	if err := fetch(ctx, "https://api.github.com/repos/"+repo+"/releases/latest", &body, 4<<20); err != nil {
		return Release{}, err
	}
	var release Release
	if err := json.Unmarshal([]byte(body.String()), &release); err != nil {
		return Release{}, err
	}
	if v := canonical(release.Tag); v == "" || semver.Prerelease(v) != "" {
		return Release{}, fmt.Errorf("invalid stable release tag %q", release.Tag)
	}
	return release, nil
}

func verify(manifest, name string, digest []byte) error {
	found := false
	for line := range strings.SplitSeq(manifest, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != name {
			continue
		}
		if found || !strings.EqualFold(fields[0], hex.EncodeToString(digest)) {
			return fmt.Errorf("invalid SHA-256 checksum for %s", name)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("missing SHA-256 checksum for %s", name)
	}
	return nil
}

func download(ctx context.Context, repo, tag, archive, binary string) error {
	base := "https://github.com/" + repo + "/releases/download/" + tag + "/"
	name := archiveName(tag, runtime.GOOS, runtime.GOARCH)
	var sums strings.Builder
	if err := fetch(ctx, base+"checksums.txt", &sums, 1<<20); err != nil {
		return err
	}
	f, err := os.Create(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if err := fetch(ctx, base+name, io.MultiWriter(f, h), 512<<20); err != nil {
		return err
	}
	if err := verify(sums.String(), name, h.Sum(nil)); err != nil {
		return err
	}
	size, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(binary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	err = extract(io.NewSectionReader(f, 0, size), name, out)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return err
}

// Only read GoReleaser's wrapped executable; never unpack archive paths to disk.
func extract(src *io.SectionReader, name string, out io.Writer) error {
	if strings.HasSuffix(name, ".zip") {
		z, err := zip.NewReader(src, src.Size())
		if err != nil {
			return err
		}
		for _, entry := range z.File {
			if entry.Name == strings.TrimSuffix(name, ".zip")+"/crux.exe" && entry.Mode().IsRegular() && entry.UncompressedSize64 > 0 {
				r, err := entry.Open()
				if err != nil {
					return err
				}
				defer r.Close()
				return copyLimited(out, r, 512<<20)
			}
		}
	} else {
		gz, err := gzip.NewReader(src)
		if err != nil {
			return err
		}
		defer gz.Close()
		t := tar.NewReader(io.LimitReader(gz, 1<<30))
		for {
			h, err := t.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if h.Name == strings.TrimSuffix(name, ".tar.gz")+"/crux" && h.Typeflag == tar.TypeReg && h.Size > 0 {
				return copyLimited(out, t, 512<<20)
			}
		}
	}
	return errors.New("release archive has no matching Crux executable")
}
