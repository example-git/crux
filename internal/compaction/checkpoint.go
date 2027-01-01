package compaction

import "github.com/example-git/crux/internal/compaction/checkpoint"

type Info = checkpoint.Info

func Body(summary string) string { return checkpoint.Body(summary) }

func ParseInfo(summary string) (Info, bool) { return checkpoint.ParseInfo(summary) }

// Preview is a checkpoint that has been written but not adopted.
//
// Previewing exists because a checkpoint is a lossy rewrite of the session, and
// discovering it dropped something important after the fact is worse than
// waiting a moment to read it. Staging keeps the row so accepting costs no
// second model call, and keeps every field the commit would have written, so
// accepting cannot disagree with the plan that produced the text.
type Preview struct {
	// CheckpointID is the staged row. CutID is the first message the retained
	// tail starts at, empty when the whole transcript was summarized.
	CheckpointID string
	CutID        string
	Text         string
	// Replaced and Kept count messages on each side of the cut.
	Replaced int
	Kept     int
	// PromptTokens is exactly what the session's prompt counter becomes on
	// acceptance, recomputed here rather than at commit so the two paths can
	// never drift. The completion counter is deliberately absent: a
	// checkpoint's own text already sits inside the prompt it produces.
	PromptTokens int64
}
