package automemory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/example-git/crux/internal/sqlitedriver"
)

const (
	openSightDecayLambda     = 0.035
	openSightActiveThreshold = 1.0
	openSightMaxTopicBytes   = 3200
)

type openSightProfile struct {
	Summary       string `json:"summary"`
	ActiveThreads []struct {
		Title     string `json:"title"`
		MasterTag string `json:"master_tag"`
		Summary   string `json:"summary"`
	} `json:"active_threads"`
	Corrections []struct {
		MasterTag string `json:"master_tag"`
		Text      string `json:"text"`
	} `json:"corrections"`
}

type openSightTopicMeta struct {
	Slug      string `json:"slug"`
	Title     string `json:"title"`
	MasterTag string `json:"master_tag"`
	Summary   string `json:"summary"`
}

type openSightWeight struct {
	ID             string
	Name           string
	MasterTag      string
	Category       string
	RawScore       float64
	PeakScore      float64
	EpisodeCount   int
	LastSeen       string
	Pinned         bool
	EffectiveScore float64
	State          string
}

func openSightDir() string {
	if v := strings.TrimSpace(os.Getenv("OPENSIGHT_DISABLE")); v == "1" || strings.EqualFold(v, "true") {
		return ""
	}
	if env := strings.TrimSpace(os.Getenv("OPENSIGHT_HOME")); env != "" {
		if info, err := os.Stat(env); err == nil && info.IsDir() {
			return env
		}
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	dir := filepath.Join(home, ".opensight")
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return dir
	}
	return ""
}

func openSightTagFilter() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OPENSIGHT_TAG_FILTER"))) {
	case "regular", "nsfw":
		return strings.ToLower(strings.TrimSpace(os.Getenv("OPENSIGHT_TAG_FILTER")))
	default:
		return ""
	}
}

func openSightReadOnlyDB(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return sqlitedriver.Open(path, sqlitedriver.Options{ReadOnly: true})
}

func computeOpenSightEffective(w *openSightWeight, ref time.Time) {
	if w.Pinned {
		w.EffectiveScore = w.RawScore
		w.State = "active"
		return
	}
	daysIdle := 0.0
	if last, err := time.Parse(time.RFC3339, w.LastSeen); err == nil {
		if d := ref.Sub(last).Hours() / 24.0; d > 0 {
			daysIdle = d
		}
	}
	ep := w.EpisodeCount
	if ep < 1 {
		ep = 1
	}
	floorRatio := math.Min(0.30, 0.12+0.05*math.Log1p(float64(ep)))
	sign := 1.0
	if w.RawScore < 0 {
		sign = -1.0
	}
	floorVal := 0.0
	if w.PeakScore != 0 {
		floorVal = sign * math.Abs(w.PeakScore) * floorRatio
	}
	if math.Abs(w.RawScore) <= math.Abs(floorVal) {
		w.EffectiveScore = w.RawScore
	} else {
		w.EffectiveScore = floorVal + (w.RawScore-floorVal)*math.Exp(-openSightDecayLambda*daysIdle)
	}
	if math.Abs(w.EffectiveScore) >= openSightActiveThreshold {
		w.State = "active"
	} else {
		w.State = "dormant"
	}
}

func loadOpenSightWeights(dir, tagFilter string, limit int) []openSightWeight {
	db, err := openSightReadOnlyDB(filepath.Join(dir, "weights.db"))
	if err != nil {
		return nil
	}
	defer db.Close()

	query := "SELECT id, name, master_tag, category, raw_score, peak_score, episode_count, last_seen, pinned FROM preferences"
	var args []any
	if tagFilter != "" {
		query += " WHERE master_tag = ?"
		args = append(args, tagFilter)
	}
	rows, err := db.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

	now := time.Now().UTC()
	var items []openSightWeight
	for rows.Next() {
		var w openSightWeight
		var pinned int
		if err := rows.Scan(&w.ID, &w.Name, &w.MasterTag, &w.Category, &w.RawScore, &w.PeakScore, &w.EpisodeCount, &w.LastSeen, &pinned); err != nil {
			continue
		}
		w.Pinned = pinned != 0
		computeOpenSightEffective(&w, now)
		items = append(items, w)
	}
	if rows.Err() != nil {
		return nil
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Pinned != items[j].Pinned {
			return items[i].Pinned
		}
		a, b := math.Abs(items[i].EffectiveScore), math.Abs(items[j].EffectiveScore)
		if a == b {
			return items[i].ID < items[j].ID
		}
		return a > b
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

// openSightGeneralBlock returns a compact always-on profile block for <persistent_memory>,
// or "" quietly if OpenSight is not present or has no compiled data.
func openSightGeneralBlock(dir string) string {
	if dir == "" {
		return ""
	}
	tagFilter := openSightTagFilter()

	var profile openSightProfile
	if raw, err := os.ReadFile(filepath.Join(dir, "compiled-profile.json")); err == nil {
		_ = json.Unmarshal(raw, &profile)
	}
	topWeights := loadOpenSightWeights(dir, tagFilter, 10)

	var topics map[string]openSightTopicMeta
	if raw, err := os.ReadFile(filepath.Join(dir, "topics", "index.json")); err == nil {
		_ = json.Unmarshal(raw, &topics)
	}

	if profile.Summary == "" && len(topWeights) == 0 && len(topics) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n## OpenSight Profile (local activity memory)\n\n")
	if strings.TrimSpace(profile.Summary) != "" {
		b.WriteString(strings.TrimSpace(profile.Summary))
		b.WriteString("\n\n")
	}
	if len(profile.Corrections) > 0 {
		b.WriteString("### Explicit corrections\n")
		for _, c := range profile.Corrections {
			if tagFilter != "" && c.MasterTag != "" && c.MasterTag != tagFilter {
				continue
			}
			fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(c.Text))
		}
		b.WriteByte('\n')
	}
	if len(profile.ActiveThreads) > 0 {
		b.WriteString("### Active threads (last 72h)\n")
		for _, t := range profile.ActiveThreads {
			if tagFilter != "" && t.MasterTag != "" && t.MasterTag != tagFilter {
				continue
			}
			fmt.Fprintf(&b, "- [%s] **%s**: %s\n", t.MasterTag, t.Title, strings.TrimSpace(t.Summary))
		}
		b.WriteByte('\n')
	}
	if len(topWeights) > 0 {
		b.WriteString("### Top weighted preferences\n")
		for _, w := range topWeights {
			fmt.Fprintf(&b, "- [%s/%s] %s (%+.1f, n=%d)\n", w.MasterTag, w.Category, w.Name, w.EffectiveScore, w.EpisodeCount)
		}
		b.WriteByte('\n')
	}
	if len(topics) > 0 {
		slugs := make([]string, 0, len(topics))
		for slug, meta := range topics {
			if tagFilter != "" && meta.MasterTag != "" && meta.MasterTag != tagFilter {
				continue
			}
			slugs = append(slugs, fmt.Sprintf("%s [%s]", slug, meta.MasterTag))
		}
		sort.Strings(slugs)
		if len(slugs) > 0 {
			fmt.Fprintf(&b, "Topics available (%d): %s\n", len(slugs), strings.Join(slugs, ", "))
		}
	}
	return b.String()
}

// openSightRelevant recalls up to limit relevant topic deep-dives from ~/.opensight/search.db
// for the current user prompt, returning "" quietly if OpenSight is absent or has no match.
func openSightRelevant(ctx context.Context, dir, query string, limit int) string {
	if dir == "" || limit <= 0 {
		return ""
	}
	words := queryWords(query)
	if len(words) == 0 {
		return ""
	}
	db, err := openSightReadOnlyDB(filepath.Join(dir, "search.db"))
	if err != nil {
		return ""
	}
	defer db.Close()

	// Build a safe OR FTS5 query from extracted prompt terms (capped to 8 terms).
	terms := make([]string, 0, min(len(words), 8))
	for _, w := range slices.Sorted(maps.Keys(words)) {
		terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
		if len(terms) >= 8 {
			break
		}
	}
	if len(terms) == 0 {
		return ""
	}
	ftsQuery := strings.Join(terms, " OR ")
	tagFilter := openSightTagFilter()

	sqlStr := `SELECT path, title, master_tag FROM docs_fts WHERE kind = 'topic' AND docs_fts MATCH ?`
	args := []any{ftsQuery}
	if tagFilter != "" {
		sqlStr += ` AND master_tag = ?`
		args = append(args, tagFilter)
	}
	sqlStr += ` ORDER BY bm25(docs_fts), path, rowid LIMIT ?`
	args = append(args, limit)

	rows, err := db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return ""
	}
	defer rows.Close()

	var b strings.Builder
	for rows.Next() {
		var path, title, tag string
		if err := rows.Scan(&path, &title, &tag); err != nil {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) == 0 {
			continue
		}
		text := strings.TrimSpace(string(raw))
		if len(text) > openSightMaxTopicBytes {
			end := openSightMaxTopicBytes
			for end > 0 && !utf8.RuneStart(text[end]) {
				end--
			}
			text = text[:end] + "\n[... truncated]"
		}
		fmt.Fprintf(&b, "<opensight_topic title=%q tag=%q path=%q>\n%s\n</opensight_topic>\n", title, tag, path, text)
	}
	if rows.Err() != nil {
		return ""
	}
	return b.String()
}
