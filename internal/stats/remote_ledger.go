package stats

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/example-git/crux/internal/config"
)

const remoteRelayLedgerFilename = "remote-relay-usage.jsonl"

var remoteLedgerMu sync.Mutex

// RemoteRelayUsageEntry records token and cost usage from one client-relayed
// LLM call executed against a remote Crux server so workstation-local
// `Settings -> 5 Stats` retains accurate totals even after remote VMs vanish.
type RemoteRelayUsageEntry struct {
	Timestamp        time.Time `json:"timestamp"`
	ServerAddr       string    `json:"server_addr,omitempty"`
	WorkspaceID      string    `json:"workspace_id,omitempty"`
	SessionID        string    `json:"session_id,omitempty"`
	Provider         string    `json:"provider"`
	Model            string    `json:"model"`
	PromptTokens     int64     `json:"prompt_tokens"`
	CompletionTokens int64     `json:"completion_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	Cost             float64   `json:"cost,omitempty"`
}

// RecordRemoteRelayUsage appends a usage entry to the workstation-local ledger.
func RecordRemoteRelayUsage(entry RemoteRelayUsageEntry) error {
	return RecordRemoteRelayUsageAt(config.CentralizedWorkspacesDir(), entry)
}

// RecordRemoteRelayUsageAt appends a usage entry under workspacesRoot.
func RecordRemoteRelayUsageAt(workspacesRoot string, entry RemoteRelayUsageEntry) error {
	if workspacesRoot == "" {
		return nil
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	if entry.TotalTokens == 0 {
		entry.TotalTokens = entry.PromptTokens + entry.CompletionTokens
	}
	if entry.TotalTokens == 0 && entry.Cost == 0 {
		return nil
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	remoteLedgerMu.Lock()
	defer remoteLedgerMu.Unlock()
	if err := os.MkdirAll(workspacesRoot, 0o700); err != nil {
		return err
	}
	path := filepath.Join(workspacesRoot, remoteRelayLedgerFilename)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

func loadRemoteRelayStats(workspacesRoot string) *Stats {
	if workspacesRoot == "" {
		return nil
	}
	path := filepath.Join(workspacesRoot, remoteRelayLedgerFilename)
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	s := &Stats{GeneratedAt: time.Now().UTC()}
	byDay := map[string]*DailyUsage{}
	byModel := map[string]*ModelUsage{}
	byHour := map[int]int64{}
	byWeekday := map[int]*DayOfWeekUsage{}
	seenSessions := map[string]struct{}{}
	count := 0

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var entry RemoteRelayUsageEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			continue
		}
		count++
		ts := entry.Timestamp.UTC()
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		dayKey := ts.Format("2006-01-02")
		totalTokens := entry.TotalTokens
		if totalTokens == 0 {
			totalTokens = entry.PromptTokens + entry.CompletionTokens
		}
		s.Total.TotalPromptTokens += entry.PromptTokens
		s.Total.TotalCompletionTokens += entry.CompletionTokens
		s.Total.TotalTokens += totalTokens
		s.Total.TotalCost += entry.Cost
		s.Total.TotalMessages++
		isNewSession := false
		if entry.SessionID != "" {
			if _, ok := seenSessions[entry.SessionID]; !ok {
				seenSessions[entry.SessionID] = struct{}{}
				s.Total.TotalSessions++
				isNewSession = true
			}
		}
		d := byDay[dayKey]
		if d == nil {
			d = &DailyUsage{Day: dayKey}
			byDay[dayKey] = d
		}
		d.PromptTokens += entry.PromptTokens
		d.CompletionTokens += entry.CompletionTokens
		d.TotalTokens += totalTokens
		d.Cost += entry.Cost
		if isNewSession {
			d.SessionCount++
		}
		modelKey := entry.Provider + "\x00" + entry.Model
		m := byModel[modelKey]
		if m == nil {
			m = &ModelUsage{Provider: entry.Provider, Model: entry.Model}
			byModel[modelKey] = m
		}
		m.MessageCount++
		byHour[ts.Hour()]++
		wd := int(ts.Weekday())
		w := byWeekday[wd]
		if w == nil {
			w = &DayOfWeekUsage{DayOfWeek: wd, DayName: dayNames[wd]}
			byWeekday[wd] = w
		}
		if isNewSession {
			w.SessionCount++
		}
		w.PromptTokens += entry.PromptTokens
		w.CompletionTokens += entry.CompletionTokens
	}
	if count == 0 {
		return nil
	}
	for _, d := range byDay {
		s.UsageByDay = append(s.UsageByDay, *d)
	}
	for _, m := range byModel {
		s.UsageByModel = append(s.UsageByModel, *m)
	}
	for h, c := range byHour {
		s.UsageByHour = append(s.UsageByHour, HourlyUsage{Hour: h, SessionCount: c})
	}
	for _, w := range byWeekday {
		s.UsageByDayOfWeek = append(s.UsageByDayOfWeek, *w)
	}
	return s
}
