package model

import (
	"strings"
	"unicode/utf8"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/tuiloop"
)

// Blocks end at line boundaries because terminal matches never cross a line.
// Only offsets and hashed trigrams survive a search, not the rendered text.
type searchBlock struct {
	start, end, line int
	bits             []uint64
}

type searchBlocks []searchBlock

type searchEntry struct {
	version           uint64
	width             int
	visible, expanded searchBlocks
}

func (m *Chat) resetSearchIndex() {
	m.searchIndex = nil
	m.searchEpoch++
}

func gramBit(s string, words int) (int, uint64) {
	x := uint32(s[0])<<16 | uint32(s[1])<<8 | uint32(s[2])
	x *= 0x9e3779b1
	x ^= x >> 16
	return int(x>>6) % words, uint64(1) << (x & 63)
}

func (b searchBlock) candidate(q string) bool {
	for i := 0; i+3 <= len(q); i++ {
		word, bit := gramBit(q[i:], len(b.bits))
		if b.bits[word]&bit == 0 {
			return false
		}
	}
	return true
}

func (blocks searchBlocks) candidate(q string) bool {
	for _, block := range blocks {
		if block.candidate(q) {
			return true
		}
	}
	return blocks == nil
}

func originalBounds(plain, lower string, start, end int) (int, int) {
	// Unicode lowercasing can change UTF-8 byte lengths, but not rune counts.
	a, b := utf8.RuneCountInString(lower[:start]), utf8.RuneCountInString(lower[:end])
	first, n := 0, 0
	for i := range plain {
		if n == a {
			first = i
		}
		if n == b {
			return first, i
		}
		n++
	}
	return first, len(plain)
}

func (blocks *searchBlocks) scan(matches []chatSearchMatch, text, q string, idx, offset int, expanded, cache bool) []chatSearchMatch {
	if text == "" {
		return matches
	}
	if n := len(*blocks); n > 0 && (*blocks)[n-1].end != len(text) {
		*blocks = nil
	}
	building := *blocks == nil
	scan := func(b searchBlock) {
		line := b.line
		for raw := range strings.SplitSeq(text[b.start:b.end], "\n") {
			plain := ansi.Strip(raw)
			lower := strings.ToLower(plain)
			if building && cache {
				for i := 0; i+3 <= len(lower); i++ {
					word, bit := gramBit(lower[i:], len(b.bits))
					b.bits[word] |= bit
				}
			}
			matches = appendLineMatches(matches, idx, line, plain, lower, q, expanded, offset)
			line++
		}
	}
	if !building {
		for _, b := range *blocks {
			if b.candidate(q) {
				scan(b)
			}
		}
		return matches
	}
	for start, line := 0, 0; start < len(text); {
		end := min(len(text), start+8192)
		if next := strings.IndexByte(text[end:], '\n'); next >= 0 && end+next+1 < len(text) {
			end += next
		} else {
			end = len(text)
		}
		b := searchBlock{start: start, end: end, line: line}
		if cache {
			// One bit per two rendered bytes, rounded up to a machine word.
			b.bits = make([]uint64, (end-start+127)/128)
			*blocks = append(*blocks, b)
		}
		scan(b)
		line += strings.Count(text[start:end], "\n") + 1
		start = end + 1
	}
	return matches
}

type searchInput struct {
	idx, offset       int
	visible, expanded string
	entry             searchEntry
	cache             bool
}

type transcriptSearch struct {
	epoch              uint64
	width, next, limit int
	query              string
	matches            []chatSearchMatch
}

type transcriptBatch struct {
	job     *transcriptSearch
	next    int
	inputs  []searchInput
	matches []chatSearchMatch
}

func scanTranscript(job *transcriptSearch, inputs []searchInput, next int) transcriptBatch {
	// Only one batch per job is in flight. Append directly to its result
	// buffer instead of copying every match through item and batch slices.
	result := transcriptBatch{job: job, inputs: inputs, next: next, matches: job.matches}
	for i := range inputs {
		in := &inputs[i]
		start := len(result.matches)
		result.matches = in.entry.visible.scan(result.matches, in.visible, job.query, in.idx, in.offset, false, in.cache)
		if start == len(result.matches) {
			result.matches = in.entry.expanded.scan(result.matches, in.expanded, job.query, in.idx, 0, true, in.cache)
		} else if in.expanded != "" {
			expanded := in.entry.expanded.scan(nil, in.expanded, job.query, in.idx, 0, true, in.cache)
			if len(expanded) > len(result.matches)-start {
				result.matches = append(result.matches[:start], expanded...)
			}
		}
		in.visible, in.expanded = "", ""
	}
	return result
}

func (m *Chat) searchWidth() int {
	if width := m.list.Width(); width > 0 {
		return width
	}
	return 80
}

func (m *UI) continueTranscriptSearch() tuiloop.Cmd {
	job := m.pendingSearch
	inputs, next := m.chat.searchBatch(job.next, job.limit, job.width, job.query)
	if job.limit <= warmMaxBatchSize {
		bytes := 0
		for _, input := range inputs {
			bytes += len(input.visible) + len(input.expanded)
		}
		if bytes <= 64*1024 {
			return m.acceptTranscriptBatch(scanTranscript(job, inputs, next))
		}
	}
	return func() tuiloop.Msg { return scanTranscript(job, inputs, next) }
}

func (m *UI) acceptTranscriptBatch(batch transcriptBatch) tuiloop.Cmd {
	job := batch.job
	if m.pendingSearch != job {
		return nil
	}
	if job.epoch != m.chat.searchEpoch || job.width != m.chat.searchWidth() {
		return m.updateChatSearch(m.chatSearchQuery)
	}
	for _, input := range batch.inputs {
		if input.cache {
			m.chat.searchIndex[input.idx] = input.entry
		}
	}
	job.next = batch.next
	job.matches = batch.matches
	if job.next < job.limit {
		return m.continueTranscriptSearch()
	}
	m.pendingSearch = nil
	m.chatSearchMatches = job.matches
	m.chatSearchIdx = nearestSearchMatchIndex(job.matches, m.chatSearchAnchorItem, m.chatSearchAnchorLine)
	return m.focusChatSearchMatch(m.chatSearchIdx)
}
