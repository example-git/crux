package agent

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/home"
	"github.com/example-git/crux/internal/proto"
	"gopkg.in/yaml.v3"
)

var agentEditMu sync.Mutex

func AgentFiles(workingDir string, cfg *config.Config, request proto.AgentFilesRequest) ([]proto.AgentFile, error) {
	agentEditMu.Lock()
	defer agentEditMu.Unlock()
	dirs := map[agentDefinitionSource]string{agentDefinitionSourceUser: filepath.Join(home.Dir(), ".ai-cli", "agents")}
	if strings.TrimSpace(workingDir) != "" {
		dirs[agentDefinitionSourceProject] = filepath.Join(workingDir, ".ai-cli", "agents")
	}
	return agentFilesInDirs(dirs, cfg, request)
}

func agentFilesInDirs(dirs map[agentDefinitionSource]string, cfg *config.Config, request proto.AgentFilesRequest) ([]proto.AgentFile, error) {
	if edit := request.Edit; edit != nil {
		source := agentDefinitionSource(edit.Scope)
		dir := dirs[source]
		if dir == "" || !filepath.IsLocal(edit.File) || filepath.Base(edit.File) != edit.File || filepath.Ext(edit.File) != ".md" {
			return nil, fmt.Errorf("%w: invalid agent file", ErrInvalidAgentDefinition)
		}
		path := filepath.Join(dir, edit.File)
		parsed, err := parseAgentDefinitionContent(path, source, cfg, edit.Content)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidAgentDefinition, err)
		}
		peers, err := readAgentFiles(dir, source, cfg)
		if err != nil {
			return nil, err
		}
		found := false
		for _, peer := range peers {
			if peer.File == edit.File {
				found = peer.Revision == edit.Revision
			} else if peer.Name == parsed.Name {
				return nil, fmt.Errorf("%w: %s", ErrAgentDefinitionExists, peer.File)
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: file changed or removed; reopen before saving", ErrInvalidAgentDefinition)
		}
		if err := config.AtomicWriteFile(path, []byte(edit.Content), 0o600); err != nil {
			return nil, err
		}
	}
	var files []proto.AgentFile
	project := map[string]bool{}
	for _, source := range []agentDefinitionSource{agentDefinitionSourceProject, agentDefinitionSourceUser} {
		if dirs[source] == "" {
			continue
		}
		entries, err := readAgentFiles(dirs[source], source, cfg)
		if err != nil {
			return nil, err
		}
		for _, f := range entries {
			if source == agentDefinitionSourceProject {
				project[f.Name] = true
			} else {
				f.Overridden = project[f.Name]
			}
			files = append(files, f)
		}
	}
	return files, nil
}

func readAgentFiles(dir string, source agentDefinitionSource, cfg *config.Config) ([]proto.AgentFile, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []proto.AgentFile
	seen := map[string]int{}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".md" || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		f := proto.AgentFile{AgentFileEdit: proto.AgentFileEdit{Scope: string(source), File: entry.Name(), Revision: fmt.Sprintf("%x", sha256.Sum256(data)), Content: string(data)}}
		header, _, err := splitAgentDefinitionFrontmatter(f.Content)
		var meta agentDefinitionFrontmatter
		if err == nil {
			err = yaml.Unmarshal([]byte(header), &meta)
		}
		if err == nil {
			f.Name = meta.Name
			f.Description = meta.Description
			f.Model = meta.Model
		}
		def, err := parseAgentDefinitionContent(path, source, cfg, f.Content)
		if err != nil {
			f.Problem = err.Error()
			f.Name = invalidAgentDefinition(path, source, f.Content, err).Name
		} else {
			f.Name = def.Name
		}
		if i, ok := seen[f.Name]; ok && f.Name != "" {
			f.Problem = "Duplicate name in " + f.Scope
			files[i].Problem = f.Problem
		}
		seen[f.Name] = len(files)
		files = append(files, f)
	}
	return files, nil
}
