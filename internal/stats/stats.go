// Package stats collects and aggregates Crux usage statistics (sessions,
// tokens, costs, models, tools, daily and weekday activity) from SQLite
// databases in read-only mode for both the CLI and the TUI Settings screen.
package stats

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/db"
	"github.com/example-git/crux/internal/fsext"
	"github.com/example-git/crux/internal/projects"
)

var dayNames = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

type Stats struct {
	GeneratedAt       time.Time          `json:"generated_at"`
	Total             TotalStats         `json:"total"`
	UsageByDay        []DailyUsage       `json:"usage_by_day"`
	UsageByModel      []ModelUsage       `json:"usage_by_model"`
	UsageByHour       []HourlyUsage      `json:"usage_by_hour"`
	UsageByDayOfWeek  []DayOfWeekUsage   `json:"usage_by_day_of_week"`
	RecentActivity    []DailyActivity    `json:"recent_activity"`
	AvgResponseTimeMs float64            `json:"avg_response_time_ms"`
	ToolUsage         []ToolUsage        `json:"tool_usage"`
	HourDayHeatmap    []HourDayHeatmapPt `json:"hour_day_heatmap"`
	ProjectCount      int                `json:"project_count"`
}

type TotalStats struct {
	TotalSessions         int64   `json:"total_sessions"`
	TotalPromptTokens     int64   `json:"total_prompt_tokens"`
	TotalCompletionTokens int64   `json:"total_completion_tokens"`
	TotalTokens           int64   `json:"total_tokens"`
	TotalCost             float64 `json:"total_cost"`
	TotalMessages         int64   `json:"total_messages"`
	AvgTokensPerSession   float64 `json:"avg_tokens_per_session"`
	AvgMessagesPerSession float64 `json:"avg_messages_per_session"`
}

type DailyUsage struct {
	Day              string  `json:"day"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	TotalTokens      int64   `json:"total_tokens"`
	Cost             float64 `json:"cost"`
	SessionCount     int64   `json:"session_count"`
}

type ModelUsage struct {
	Model        string `json:"model"`
	Provider     string `json:"provider"`
	MessageCount int64  `json:"message_count"`
}

type HourlyUsage struct {
	Hour         int   `json:"hour"`
	SessionCount int64 `json:"session_count"`
}

type DayOfWeekUsage struct {
	DayOfWeek        int    `json:"day_of_week"`
	DayName          string `json:"day_name"`
	SessionCount     int64  `json:"session_count"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
}

type DailyActivity struct {
	Day          string  `json:"day"`
	SessionCount int64   `json:"session_count"`
	TotalTokens  int64   `json:"total_tokens"`
	Cost         float64 `json:"cost"`
}

type ToolUsage struct {
	ToolName  string `json:"tool_name"`
	CallCount int64  `json:"call_count"`
}

type HourDayHeatmapPt struct {
	DayOfWeek    int   `json:"day_of_week"`
	Hour         int   `json:"hour"`
	SessionCount int64 `json:"session_count"`
}

// CollectFromDataDir reads usage statistics from <dataDir>/crux.db in
// read-only mode without migrating or locking the active workspace database.
func CollectFromDataDir(ctx context.Context, dataDir string) (*Stats, error) {
	if dataDir == "" {
		return &Stats{GeneratedAt: time.Now().UTC()}, nil
	}
	dbPath := filepath.Join(dataDir, "crux.db")
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return &Stats{GeneratedAt: time.Now().UTC()}, nil
		}
		return nil, err
	}
	conn, err := db.ConnectReadOnly(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	s, err := Gather(ctx, conn)
	if err != nil {
		return nil, err
	}
	s.ProjectCount = 1
	return s, nil
}

// CollectAll aggregates usage statistics across currentDataDir, every
// centralized workspace database under workspacesRoot, and all entries in
// projects.json (deduplicated by canonical DB path).
func CollectAll(ctx context.Context, workspacesRoot, currentDataDir string) (*Stats, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	var dbPaths []string
	addDir := func(dir string) {
		if dir == "" || ctx.Err() != nil {
			return
		}
		dbPath := filepath.Join(dir, "crux.db")
		if canonical, err := fsext.CanonicalPath(dbPath); err == nil && canonical != "" {
			dbPath = canonical
		}
		if _, ok := seen[dbPath]; ok {
			return
		}
		if _, err := os.Stat(dbPath); err != nil {
			return
		}
		seen[dbPath] = struct{}{}
		dbPaths = append(dbPaths, dbPath)
	}

	addDir(currentDataDir)

	if workspacesRoot != "" {
		if entries, err := os.ReadDir(workspacesRoot); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					addDir(filepath.Join(workspacesRoot, e.Name()))
				}
			}
		}
	}

	if projList, err := projects.Load(); err == nil {
		for _, p := range projList.Projects {
			addDir(p.DataDir)
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	remoteStats := loadRemoteRelayStats(workspacesRoot)
	if len(dbPaths) == 0 {
		if remoteStats == nil {
			return &Stats{GeneratedAt: time.Now().UTC()}, nil
		}
		merged := Merge([]*Stats{remoteStats})
		merged.ProjectCount = 1
		return merged, nil
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results []*Stats
	)
	sem := make(chan struct{}, 8)
collect:
	for _, dbPath := range dbPaths {
		select {
		case <-ctx.Done():
			break collect
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			defer func() { <-sem }()

			conn, err := db.ConnectReadOnly(ctx, path)
			if err != nil {
				return
			}
			defer conn.Close()

			s, err := Gather(ctx, conn)
			if err != nil {
				return
			}
			mu.Lock()
			results = append(results, s)
			mu.Unlock()
		}(dbPath)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if remoteStats != nil {
		results = append(results, remoteStats)
	}
	merged := Merge(results)
	merged.ProjectCount = len(results)
	return merged, nil
}

// Gather executes all stats queries against an open SQLite connection.
func Gather(ctx context.Context, conn *sql.DB) (*Stats, error) {
	q := db.New(conn)
	s := &Stats{GeneratedAt: time.Now().UTC()}

	if total, err := q.GetTotalStats(ctx); err == nil {
		s.Total = TotalStats{
			TotalSessions:         total.TotalSessions,
			TotalPromptTokens:     toInt64(total.TotalPromptTokens),
			TotalCompletionTokens: toInt64(total.TotalCompletionTokens),
			TotalCost:             toFloat64(total.TotalCost),
			TotalMessages:         toInt64(total.TotalMessages),
			AvgTokensPerSession:   toFloat64(total.AvgTokensPerSession),
			AvgMessagesPerSession: toFloat64(total.AvgMessagesPerSession),
		}
		s.Total.TotalTokens = s.Total.TotalPromptTokens + s.Total.TotalCompletionTokens
	}

	if byDay, err := q.GetUsageByDay(ctx); err == nil {
		for _, r := range byDay {
			pt := toInt64(r.PromptTokens)
			ct := toInt64(r.CompletionTokens)
			s.UsageByDay = append(s.UsageByDay, DailyUsage{
				Day:              toString(r.Day),
				PromptTokens:     pt,
				CompletionTokens: ct,
				TotalTokens:      pt + ct,
				Cost:             toFloat64(r.Cost),
				SessionCount:     r.SessionCount,
			})
		}
	}

	if byModel, err := q.GetUsageByModel(ctx); err == nil {
		for _, r := range byModel {
			s.UsageByModel = append(s.UsageByModel, ModelUsage{
				Model:        toString(r.Model),
				Provider:     toString(r.Provider),
				MessageCount: r.MessageCount,
			})
		}
	}

	if byHour, err := q.GetUsageByHour(ctx); err == nil {
		for _, r := range byHour {
			s.UsageByHour = append(s.UsageByHour, HourlyUsage{
				Hour:         int(r.Hour),
				SessionCount: r.SessionCount,
			})
		}
	}

	if byDOW, err := q.GetUsageByDayOfWeek(ctx); err == nil {
		for _, r := range byDOW {
			dow := int(r.DayOfWeek)
			name := ""
			if dow >= 0 && dow < len(dayNames) {
				name = dayNames[dow]
			}
			s.UsageByDayOfWeek = append(s.UsageByDayOfWeek, DayOfWeekUsage{
				DayOfWeek:        dow,
				DayName:          name,
				SessionCount:     r.SessionCount,
				PromptTokens:     toInt64(r.PromptTokens),
				CompletionTokens: toInt64(r.CompletionTokens),
			})
		}
	}

	if recent, err := q.GetRecentActivity(ctx); err == nil {
		for _, r := range recent {
			s.RecentActivity = append(s.RecentActivity, DailyActivity{
				Day:          toString(r.Day),
				SessionCount: r.SessionCount,
				TotalTokens:  toInt64(r.TotalTokens),
				Cost:         toFloat64(r.Cost),
			})
		}
	}

	if avgSec, err := q.GetAverageResponseTime(ctx); err == nil {
		s.AvgResponseTimeMs = float64(avgSec) * 1000
	}

	if tools, err := q.GetToolUsage(ctx); err == nil {
		for _, r := range tools {
			s.ToolUsage = append(s.ToolUsage, ToolUsage{
				ToolName:  toString(r.ToolName),
				CallCount: r.CallCount,
			})
		}
	}

	if heatmap, err := q.GetHourDayHeatmap(ctx); err == nil {
		for _, r := range heatmap {
			s.HourDayHeatmap = append(s.HourDayHeatmap, HourDayHeatmapPt{
				DayOfWeek:    int(r.DayOfWeek),
				Hour:         int(r.Hour),
				SessionCount: r.SessionCount,
			})
		}
	}

	return s, nil
}

// Merge combines multiple Stats objects into a single aggregate Stats.
func Merge(list []*Stats) *Stats {
	merged := &Stats{GeneratedAt: time.Now().UTC()}
	if len(list) == 0 {
		return merged
	}
	dailyMap := make(map[string]DailyUsage)
	modelMap := make(map[string]ModelUsage)
	hourMap := make(map[int]HourlyUsage)
	dowMap := make(map[int]DayOfWeekUsage)
	recentMap := make(map[string]DailyActivity)
	toolMap := make(map[string]ToolUsage)
	heatMap := make(map[string]HourDayHeatmapPt)

	var totalRespMs float64
	var respWeight int64

	for _, s := range list {
		if s == nil {
			continue
		}
		merged.Total.TotalSessions += s.Total.TotalSessions
		merged.Total.TotalPromptTokens += s.Total.TotalPromptTokens
		merged.Total.TotalCompletionTokens += s.Total.TotalCompletionTokens
		merged.Total.TotalTokens += s.Total.TotalTokens
		merged.Total.TotalCost += s.Total.TotalCost
		merged.Total.TotalMessages += s.Total.TotalMessages
		if s.AvgResponseTimeMs > 0 && s.Total.TotalMessages > 0 {
			totalRespMs += s.AvgResponseTimeMs * float64(s.Total.TotalMessages)
			respWeight += s.Total.TotalMessages
		}

		for _, d := range s.UsageByDay {
			e := dailyMap[d.Day]
			e.Day = d.Day
			e.PromptTokens += d.PromptTokens
			e.CompletionTokens += d.CompletionTokens
			e.TotalTokens += d.TotalTokens
			e.Cost += d.Cost
			e.SessionCount += d.SessionCount
			dailyMap[d.Day] = e
		}
		for _, m := range s.UsageByModel {
			key := m.Provider + "/" + m.Model
			e := modelMap[key]
			e.Provider = m.Provider
			e.Model = m.Model
			e.MessageCount += m.MessageCount
			modelMap[key] = e
		}
		for _, h := range s.UsageByHour {
			e := hourMap[h.Hour]
			e.Hour = h.Hour
			e.SessionCount += h.SessionCount
			hourMap[h.Hour] = e
		}
		for _, d := range s.UsageByDayOfWeek {
			e := dowMap[d.DayOfWeek]
			e.DayOfWeek = d.DayOfWeek
			e.DayName = d.DayName
			e.SessionCount += d.SessionCount
			e.PromptTokens += d.PromptTokens
			e.CompletionTokens += d.CompletionTokens
			dowMap[d.DayOfWeek] = e
		}
		for _, r := range s.RecentActivity {
			e := recentMap[r.Day]
			e.Day = r.Day
			e.SessionCount += r.SessionCount
			e.TotalTokens += r.TotalTokens
			e.Cost += r.Cost
			recentMap[r.Day] = e
		}
		for _, t := range s.ToolUsage {
			e := toolMap[t.ToolName]
			e.ToolName = t.ToolName
			e.CallCount += t.CallCount
			toolMap[t.ToolName] = e
		}
		for _, pt := range s.HourDayHeatmap {
			key := fmt.Sprintf("%d-%d", pt.DayOfWeek, pt.Hour)
			e := heatMap[key]
			e.DayOfWeek = pt.DayOfWeek
			e.Hour = pt.Hour
			e.SessionCount += pt.SessionCount
			heatMap[key] = e
		}
	}

	if merged.Total.TotalSessions > 0 {
		merged.Total.AvgTokensPerSession = float64(merged.Total.TotalTokens) / float64(merged.Total.TotalSessions)
		merged.Total.AvgMessagesPerSession = float64(merged.Total.TotalMessages) / float64(merged.Total.TotalSessions)
	}
	if respWeight > 0 {
		merged.AvgResponseTimeMs = totalRespMs / float64(respWeight)
	}

	for _, v := range dailyMap {
		merged.UsageByDay = append(merged.UsageByDay, v)
	}
	sort.Slice(merged.UsageByDay, func(i, j int) bool { return merged.UsageByDay[i].Day > merged.UsageByDay[j].Day })

	for _, v := range modelMap {
		merged.UsageByModel = append(merged.UsageByModel, v)
	}
	sort.Slice(merged.UsageByModel, func(i, j int) bool { return merged.UsageByModel[i].MessageCount > merged.UsageByModel[j].MessageCount })

	for _, v := range hourMap {
		merged.UsageByHour = append(merged.UsageByHour, v)
	}
	sort.Slice(merged.UsageByHour, func(i, j int) bool { return merged.UsageByHour[i].Hour < merged.UsageByHour[j].Hour })

	for _, v := range dowMap {
		merged.UsageByDayOfWeek = append(merged.UsageByDayOfWeek, v)
	}
	sort.Slice(merged.UsageByDayOfWeek, func(i, j int) bool {
		return merged.UsageByDayOfWeek[i].DayOfWeek < merged.UsageByDayOfWeek[j].DayOfWeek
	})

	for _, v := range recentMap {
		merged.RecentActivity = append(merged.RecentActivity, v)
	}
	sort.Slice(merged.RecentActivity, func(i, j int) bool { return merged.RecentActivity[i].Day < merged.RecentActivity[j].Day })

	for _, v := range toolMap {
		merged.ToolUsage = append(merged.ToolUsage, v)
	}
	sort.Slice(merged.ToolUsage, func(i, j int) bool { return merged.ToolUsage[i].CallCount > merged.ToolUsage[j].CallCount })

	for _, v := range heatMap {
		merged.HourDayHeatmap = append(merged.HourDayHeatmap, v)
	}
	sort.Slice(merged.HourDayHeatmap, func(i, j int) bool {
		if merged.HourDayHeatmap[i].DayOfWeek != merged.HourDayHeatmap[j].DayOfWeek {
			return merged.HourDayHeatmap[i].DayOfWeek < merged.HourDayHeatmap[j].DayOfWeek
		}
		return merged.HourDayHeatmap[i].Hour < merged.HourDayHeatmap[j].Hour
	})

	return merged
}

// DiscoverCentralizedWorkspacePaths returns a map of DB path -> project working dir
// for all centralized workspace folders under workspacesRoot.
func DiscoverCentralizedWorkspacePaths(workspacesRoot string) map[string]string {
	out := make(map[string]string)
	if workspacesRoot == "" {
		return out
	}
	entries, err := os.ReadDir(workspacesRoot)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(workspacesRoot, e.Name())
		dbPath := filepath.Join(dir, "crux.db")
		if _, err := os.Stat(dbPath); err != nil {
			continue
		}
		label := e.Name()
		if raw, err := os.ReadFile(filepath.Join(dir, "workspace.json")); err == nil {
			var meta config.WorkspaceStorageMetadata
			if json.Unmarshal(raw, &meta) == nil && strings.TrimSpace(meta.WorkingDir) != "" {
				label = meta.WorkingDir
			}
		}
		out[dbPath] = label
	}
	return out
}

// FormatTokens formats a token count concisely (e.g. 1.2M, 42.5K, 850).
func FormatTokens(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(n)/1_000_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// FormatBytes formats a byte count concisely (e.g. 12.4 MiB).
func FormatBytes(b int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case sql.NullInt64:
		if x.Valid {
			return x.Int64
		}
	case sql.NullFloat64:
		if x.Valid {
			return int64(x.Float64)
		}
	}
	return 0
}

func toFloat64(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case sql.NullFloat64:
		if x.Valid {
			return x.Float64
		}
	case sql.NullInt64:
		if x.Valid {
			return float64(x.Int64)
		}
	}
	return 0
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case sql.NullString:
		if x.Valid {
			return x.String
		}
	}
	return ""
}
