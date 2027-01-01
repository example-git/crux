package format

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/ui/anim"
)

// Spinner wraps the bubbles spinner for non-interactive mode
type Spinner struct {
	done chan struct{}
	prog *tuiloop.Program
}

type model struct {
	cancel context.CancelFunc
	anim   *anim.Anim
}

func (m model) Init() tuiloop.Cmd  { return m.anim.Start() }
func (m model) View() tuiloop.View { return tuiloop.NewView(m.anim.Render()) }

// Update implements tea.Model.
func (m model) Update(msg tuiloop.Msg) (tuiloop.Model, tuiloop.Cmd) {
	switch msg := msg.(type) {
	case tuiloop.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c", "esc":
			m.cancel()
			return m, tuiloop.Quit
		}
	case anim.StepMsg:
		cmd := m.anim.Animate(msg)
		return m, cmd
	}
	return m, nil
}

// NewSpinner creates a new spinner with the given message
func NewSpinner(ctx context.Context, cancel context.CancelFunc, animSettings anim.Settings) *Spinner {
	m := model{
		anim:   anim.New(animSettings),
		cancel: cancel,
	}

	p := tuiloop.NewProgram(m, tuiloop.WithOutput(os.Stderr), tuiloop.WithContext(ctx))

	return &Spinner{
		prog: p,
		done: make(chan struct{}, 1),
	}
}

// Start begins the spinner animation
func (s *Spinner) Start() {
	go func() {
		defer close(s.done)
		_, err := s.prog.Run()
		// ensures line is cleared
		fmt.Fprint(os.Stderr, ansi.EraseEntireLine)
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, tuiloop.ErrInterrupted) {
			fmt.Fprintf(os.Stderr, "Error running spinner: %v\n", err)
		}
	}()
}

// Stop ends the spinner animation
func (s *Spinner) Stop() {
	s.prog.Quit()
	<-s.done
}
