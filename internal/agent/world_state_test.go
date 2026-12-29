package agent

import (
	"testing"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/session"
	"github.com/stretchr/testify/require"
)

func worldHistory(ids ...string) fantasy.Prompt {
	var history fantasy.Prompt
	for _, id := range ids {
		m := fantasy.NewUserMessage("authored " + id)
		m.TurnAnchor = id
		history = append(history, m)
	}
	return history
}

func TestWorldDestinationRoundTrips(t *testing.T) {
	models := map[string]Model{
		"responses":   {InstructionPolicy: fantasy.InstructionPolicyCodex},
		"messages":    {InstructionPolicy: fantasy.InstructionPolicyAnthropic},
		"antigravity": {antigravity: true},
	}
	for a, first := range models {
		for b, second := range models {
			if a == b {
				continue
			}
			t.Run(a+"-"+b+"-"+a, func(t *testing.T) {
				var store worldStore
				s := session.Session{ID: "session"}
				first.ModelCfg.Provider = a
				second.ModelCfg.Provider = b
				ka, kb := worldKeyFor(s, first, "", nil), worldKeyFor(s, second, "", nil)
				state := worldSnapshot{sections: map[string]string{"environment": "snapshot"}, hint: "first-only"}
				h := worldHistory("1")
				p := store.plan(ka, h, "1", state)
				prefix := p.render(h, first)
				require.Len(t, prefix, 2)
				require.Equal(t, fantasy.NewUserMessage("authored 1"), prefix[1])
				store.commit(p)
				state.hint = "second-only"
				h = worldHistory("1", "2")
				p = store.plan(kb, h, "2", state)
				text := promptRoleText(p.render(h, second), fantasy.MessageRoleUser)
				require.Contains(t, text, "second-only")
				require.NotContains(t, text, "first-only")
				store.commit(p)
				state.hint = ""
				h = worldHistory("1", "2", "3")
				p = store.plan(ka, h, "3", state)
				out := p.render(h, first)
				require.Len(t, out, 4)
				require.Equal(t, prefix[0], out[0])
				require.NotContains(t, promptRoleText(out, fantasy.MessageRoleUser), "second-only")
				require.Equal(t, worldHistory("1", "2", "3"), h)
			})
		}
	}
}

func TestWorldCommitDiscardAndRewind(t *testing.T) {
	var store worldStore
	key := worldKey{session: "s"}
	h := worldHistory("1", "2")
	state := worldSnapshot{sections: map[string]string{"index": "map", "visible_tools": "tools"}}
	p := store.plan(key, h, "1", state)
	store.commit(p)
	lost := store.plan(key, h, "2", worldSnapshot{hint: "lost"})
	next := store.plan(key, h, "2", worldSnapshot{})
	store.commit(lost)
	store.commit(next)
	require.Equal(t, []string{"visible_tools"}, next.next.events[1].Remove)
	require.Equal(t, "map", next.next.sections["index"])
	require.Empty(t, next.next.events[1].Hint)
	p = store.plan(key, worldHistory("1", "3"), "3", state)
	require.True(t, p.reset)
	store.discard(p)
	require.True(t, store.plan(key, h, "2", state).reset)
}

func TestWorldPromptOccupancy(t *testing.T) {
	for _, model := range []Model{{InstructionPolicy: fantasy.InstructionPolicyAnthropic}, {InstructionPolicy: fantasy.InstructionPolicyCodex}, {antigravity: true}} {
		var s session.Session
		u := fantasy.Usage{InputTokens: 85000, CacheCreationTokens: 80000, CacheReadTokens: 10000, OutputTokens: 3000, TotalTokens: 98000}
		if model.InstructionPolicy == fantasy.InstructionPolicyAnthropic {
			u.InputTokens = 5000
		}
		updateSessionTokenCounters(model, &s, u)
		require.EqualValues(t, 95000, s.PromptTokens)
		require.EqualValues(t, 3000, s.CompletionTokens)
	}
}
