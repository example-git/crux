package codebaseindex

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
)

// GenerationKey identifies the leased, filtered generation, not the active pointer.
func (r *Reader) GenerationKey() string {
	return r.catalog.Directory + "\x00" + r.filterDigest + "\x00" + strconv.FormatInt(r.catalog.IndexedAt.UnixNano(), 10)
}

type directoryCount struct {
	Directory string  `json:"directory"`
	Files     int     `json:"files"`
	Chunks    int     `json:"chunks"`
	Percent   float64 `json:"percent"`
}

var directoryMaps = struct {
	sync.Mutex
	entries map[string]string
}{entries: make(map[string]string)}

// DirectoryMap uses the same record paths as search, including for pre-existing
// indexes. No workspace walk, source decoding or embedding request is needed.
func (r *Reader) DirectoryMap(ctx context.Context) (string, error) {
	key := r.GenerationKey()
	directoryMaps.Lock()
	cached, ok := directoryMaps.entries[key]
	directoryMaps.Unlock()
	if ok {
		return cached, nil
	}
	counts := make(map[string]*directoryCount)
	seen := make(map[string]bool)
	for _, segment := range r.catalog.Segments {
		err := countSegmentPaths(ctx, filepath.Join(r.catalog.Directory, segment.Name), segment.Nodes, counts, seen)
		if err != nil {
			return "", err
		}
	}
	var rows []directoryCount
	for _, row := range counts {
		row.Percent = float64(1000*row.Chunks/max(r.catalog.Chunks, 1)) / 10
		if len(row.Directory) <= 256 {
			rows = append(rows, *row)
		}
	}
	slices.SortFunc(rows, func(a, b directoryCount) int {
		return cmp.Or(cmp.Compare(b.Chunks, a.Chunks), cmp.Compare(a.Directory, b.Directory))
	})
	filters := NormalizeProjectFilters(r.filters)
	summary := struct {
		Files   int              `json:"files"`
		Chunks  int              `json:"chunks"`
		Include []string         `json:"include,omitempty"`
		Exclude []string         `json:"exclude,omitempty"`
		Top     []directoryCount `json:"top_directories"`
	}{len(seen), r.catalog.Chunks, filters.IncludePaths, filters.ExcludePaths, rows[:min(len(rows), 12)]}
	data, err := json.Marshal(summary)
	if err != nil || len(data) > 8192 {
		return "", err
	}
	directoryMaps.Lock()
	if len(directoryMaps.entries) >= 32 {
		clear(directoryMaps.entries)
	}
	directoryMaps.entries[key] = string(data)
	directoryMaps.Unlock()
	return string(data), nil
}

func countSegmentPaths(ctx context.Context, dir string, nodes int, counts map[string]*directoryCount, seen map[string]bool) error {
	records, err := os.Open(filepath.Join(dir, "records.bin"))
	if err != nil {
		return err
	}
	defer records.Close()
	data, err := os.Open(filepath.Join(dir, "data.bin"))
	if err != nil {
		return err
	}
	defer data.Close()
	for i := 0; i < nodes; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		record, err := readStoreRecord(records, i)
		if err != nil {
			return err
		}
		buf := make([]byte, record.PathLength)
		if _, err := data.ReadAt(buf, record.PathOffset); err != nil {
			return err
		}
		file := string(buf)
		name := path.Dir(file)
		if counts[name] == nil {
			counts[name] = &directoryCount{Directory: name}
		}
		counts[name].Chunks++
		if !seen[file] {
			counts[name].Files++
			seen[file] = true
		}
	}
	return nil
}
