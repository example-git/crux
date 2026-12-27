package tuiloop

import (
	"bytes"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example-git/crux/foundation/termbuf"
)

type screenBufferTestModel struct {
	count      int
	viewCalls  atomic.Int32
	viewBufHit atomic.Int32
}

func (m *screenBufferTestModel) Init() Cmd { return nil }

func (m *screenBufferTestModel) Update(msg Msg) (Model, Cmd) {
	if n, ok := msg.(int); ok {
		m.count += n
		if m.count >= 25 {
			return m, Quit
		}
	}
	return m, nil
}

func (m *screenBufferTestModel) View() View {
	m.viewCalls.Add(1)
	return NewView("fallback")
}

func (m *screenBufferTestModel) ViewBuffer() View {
	m.viewBufHit.Add(1)
	buf := termbuf.NewScreenBuffer(20, 4)
	termbuf.NewStyledString("direct screen").Draw(&buf, buf.Bounds())
	return View{
		AltScreen: true,
		Screen:    &buf,
	}
}

func TestScreenBufferModelDirectHandoffAndCoalescing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	m := &screenBufferTestModel{}
	p := NewProgram(m, WithInput(nil), WithOutput(&out), WithWindowSize(20, 4), WithFPS(60))

	go func() {
		// Wait briefly for eventLoop to start, then send a rapid burst of 25 updates.
		time.Sleep(15 * time.Millisecond)
		for range 25 {
			p.Send(1)
		}
	}()

	finalModel, err := p.Run()
	if err != nil {
		t.Fatalf("program run failed: %v", err)
	}
	got := finalModel.(*screenBufferTestModel)
	if got.count != 25 {
		t.Fatalf("expected count=25, got %d", got.count)
	}
	if got.viewCalls.Load() != 0 {
		t.Fatalf("expected View() not to be called when ScreenBufferModel is implemented, got %d", got.viewCalls.Load())
	}
	if got.viewBufHit.Load() == 0 {
		t.Fatalf("expected ViewBuffer() to be called at least once")
	}
	if got.viewBufHit.Load() >= 25 {
		t.Fatalf("expected burst updates to coalesce renders, got %d ViewBuffer calls for 25 updates", got.viewBufHit.Load())
	}
	if !bytes.Contains(out.Bytes(), []byte("direct screen")) {
		t.Fatalf("expected rendered output to contain direct screen text, got %q", out.String())
	}
}
