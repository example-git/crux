package automemory

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	journalDirName        = ".journal"
	journalRetention      = 30 * 24 * time.Hour
	maxJournalEntryBytes  = 512 * 1024
	conflictsFileName     = ".conflicts.json"
	maxConflictRecords    = 100
	userFilePrefix        = "user:"
	maxConflictSummaryLen = 600
)

// JournalChange records one file's content before and after a mutation batch.
// Empty Before means the file was created; empty After means it was deleted.
type JournalChange struct {
	File   string `json:"file"`
	Action string `json:"action"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// JournalEntry is one applied mutation batch in a memory scope.
type JournalEntry struct {
	ID       string          `json:"id"`
	Time     time.Time       `json:"time"`
	Source   string          `json:"source"`
	Session  string          `json:"session,omitempty"`
	RevertOf string          `json:"revert_of,omitempty"`
	Changes  []JournalChange `json:"changes"`
}

// Conflict is a pending disagreement between memories that a background worker
// was not allowed to resolve on its own. Files use a "user:" prefix for
// user-scope topics; unprefixed files belong to the scope storing the record.
type Conflict struct {
	ID         string    `json:"id"`
	Created    time.Time `json:"created"`
	Source     string    `json:"source"`
	Session    string    `json:"session,omitempty"`
	Files      []string  `json:"files"`
	Summary    string    `json:"summary"`
	Suggestion string    `json:"suggestion,omitempty"`
}

func newRecordID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return time.Now().UTC().Format("20060102T150405") + "-" + hex.EncodeToString(raw[:])
}

func appendJournal(directory string, entry JournalEntry) error {
	if len(entry.Changes) == 0 {
		return nil
	}
	journalDir := filepath.Join(directory, journalDirName)
	if err := os.MkdirAll(journalDir, 0o700); err != nil {
		return err
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if len(encoded) > maxJournalEntryBytes {
		return fmt.Errorf("memory journal entry exceeds %d bytes", maxJournalEntryBytes)
	}
	path := filepath.Join(journalDir, entry.Time.UTC().Format("2006-01")+".jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(append(encoded, '\n'))
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	pruneJournal(journalDir, entry.Time)
	return nil
}

// pruneJournal removes monthly journal files whose newest possible entry is
// older than the retention window.
func pruneJournal(journalDir string, now time.Time) {
	entries, err := os.ReadDir(journalDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		month, err := time.Parse("2006-01", strings.TrimSuffix(name, ".jsonl"))
		if err != nil {
			continue
		}
		if now.Sub(month.AddDate(0, 1, 0)) > journalRetention {
			_ = os.Remove(filepath.Join(journalDir, name))
		}
	}
}

func readJournal(directory string, limit int) ([]JournalEntry, error) {
	journalDir := filepath.Join(directory, journalDirName)
	entries, err := os.ReadDir(journalDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".jsonl") {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	slices.Reverse(names)
	var result []JournalEntry
	for _, name := range names {
		file, err := os.Open(filepath.Join(journalDir, name))
		if err != nil {
			return nil, err
		}
		var monthEntries []JournalEntry
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 64*1024), maxJournalEntryBytes+1)
		for scanner.Scan() {
			var entry JournalEntry
			if json.Unmarshal(scanner.Bytes(), &entry) == nil && entry.ID != "" {
				monthEntries = append(monthEntries, entry)
			}
		}
		_ = file.Close()
		slices.Reverse(monthEntries)
		result = append(result, monthEntries...)
		if limit > 0 && len(result) >= limit {
			return result[:limit], nil
		}
	}
	return result, nil
}

func loadConflicts(directory string) ([]Conflict, error) {
	content, err := os.ReadFile(filepath.Join(directory, conflictsFileName))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var conflicts []Conflict
	if err := json.Unmarshal(content, &conflicts); err != nil {
		return nil, fmt.Errorf("decode memory conflicts: %w", err)
	}
	return conflicts, nil
}

func saveConflicts(directory string, conflicts []Conflict) error {
	if len(conflicts) > maxConflictRecords {
		conflicts = conflicts[len(conflicts)-maxConflictRecords:]
	}
	if len(conflicts) == 0 {
		err := os.Remove(filepath.Join(directory, conflictsFileName))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	encoded, err := json.MarshalIndent(conflicts, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(directory, conflictsFileName), encoded, 0o600)
}

func conflictKey(files []string) string {
	sorted := slices.Clone(files)
	slices.Sort(sorted)
	return strings.Join(sorted, "\x00")
}

// recordConflicts appends new conflicts, skipping ones that duplicate a
// pending record for the same file set.
func recordConflicts(directory string, incoming []Conflict) error {
	if len(incoming) == 0 {
		return nil
	}
	existing, err := loadConflicts(directory)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(existing))
	for _, conflict := range existing {
		seen[conflictKey(conflict.Files)] = true
	}
	for _, conflict := range incoming {
		key := conflictKey(conflict.Files)
		if len(conflict.Files) == 0 || seen[key] {
			continue
		}
		seen[key] = true
		if conflict.ID == "" {
			conflict.ID = newRecordID()
		}
		conflict.Summary = oneLine(conflict.Summary, maxConflictSummaryLen)
		conflict.Suggestion = oneLine(conflict.Suggestion, 40)
		existing = append(existing, conflict)
	}
	return saveConflicts(directory, existing)
}

// splitConflictFile resolves a conflict file reference to its scope and topic.
func splitConflictFile(reference string, storedIn Scope) (Scope, string) {
	if after, ok := strings.CutPrefix(reference, userFilePrefix); ok {
		return ScopeUser, after
	}
	if after, ok := strings.CutPrefix(reference, "project:"); ok {
		return ScopeProject, after
	}
	return storedIn, reference
}
