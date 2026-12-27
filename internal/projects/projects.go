package projects

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/lock"
)

const projectsFileName = "projects.json"

// lockDeadline bounds how long an access to projects.json waits for
// another process to finish with it.
const lockDeadline = 5 * time.Second

// Project represents a tracked project directory.
type Project struct {
	Path         string    `json:"path"`
	DataDir      string    `json:"data_dir"`
	LastAccessed time.Time `json:"last_accessed"`
}

// ProjectList holds the list of tracked projects.
type ProjectList struct {
	Projects []Project `json:"projects"`
}

var mu sync.Mutex

// projectsFilePath returns the path to the projects.json file.
func projectsFilePath() string {
	return filepath.Join(filepath.Dir(config.GlobalConfigData()), projectsFileName)
}

// lockProjects takes mu and the cross-process lock that guards
// projects.json, so that crux processes cannot interleave their reads and
// writes of the file.
func lockProjects() (string, func(), error) {
	mu.Lock()
	path := projectsFilePath()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		mu.Unlock()
		return "", nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), lockDeadline)
	defer cancel()
	release, err := lock.File(ctx, path+".lock")
	if err != nil {
		mu.Unlock()
		return "", nil, fmt.Errorf("acquire projects lock: %w", err)
	}
	return path, func() {
		release()
		mu.Unlock()
	}, nil
}

// Load reads the projects list from disk.
func Load() (*ProjectList, error) {
	path, unlock, err := lockProjects()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return load(path)
}

func load(path string) (*ProjectList, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &ProjectList{Projects: []Project{}}, nil
		}
		return nil, err
	}

	var list ProjectList
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}

	return &list, nil
}

// Save writes the projects list to disk.
func Save(list *ProjectList) error {
	path, unlock, err := lockProjects()
	if err != nil {
		return err
	}
	defer unlock()
	return save(path, list)
}

func save(path string, list *ProjectList) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}

	return config.AtomicWriteFile(path, data, 0o600)
}

// Register adds or updates a project in the list.
func Register(workingDir, dataDir string) error {
	return registerAt(workingDir, dataDir, time.Now().UTC())
}

func registerAt(workingDir, dataDir string, now time.Time) error {
	path, unlock, err := lockProjects()
	if err != nil {
		return err
	}
	defer unlock()

	list, err := load(path)
	if err != nil {
		return err
	}

	list.Projects = slices.DeleteFunc(list.Projects, func(p Project) bool {
		return p.Path == workingDir
	})
	list.Projects = slices.Insert(list.Projects, 0, Project{
		Path:         workingDir,
		DataDir:      dataDir,
		LastAccessed: now,
	})

	slices.SortStableFunc(list.Projects, func(a, b Project) int {
		if a.LastAccessed.After(b.LastAccessed) {
			return -1
		}
		if a.LastAccessed.Before(b.LastAccessed) {
			return 1
		}
		if a.Path == workingDir && b.Path != workingDir {
			return -1
		}
		if b.Path == workingDir && a.Path != workingDir {
			return 1
		}
		return 0
	})

	return save(path, list)
}

// List returns all tracked projects sorted by last accessed.
func List() ([]Project, error) {
	list, err := Load()
	if err != nil {
		return nil, err
	}
	return list.Projects, nil
}
