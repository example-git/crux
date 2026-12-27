//go:build (darwin || linux || windows || freebsd || openbsd || netbsd) && !ios && !android

package clipboard

import (
	"bytes"
	"context"
	"errors"
	"time"

	"golang.design/x/clipboard"
)

// A clipboard is shared with every other program on the machine, and a write
// is not one atomic step: the backend clears the clipboard and then sets the
// new contents. Retry a few times with read-back verification so transient
// contention does not silently lose a copy.
const (
	writeAttempts = 3
	retryDelay    = 5 * time.Millisecond
)

func ready() bool {
	return clipboard.Init() == nil
}

func initClipboard() error {
	return clipboard.Init()
}

func writeText(text string) {
	if !ready() {
		return
	}
	for attempt := range writeAttempts {
		if attempt > 0 {
			time.Sleep(retryDelay)
		}
		if attemptWriteText(text) {
			return
		}
	}
}

func attemptWriteText(text string) bool {
	if _, err := clipboard.Write(context.Background(), clipboard.FmtText, []byte(text)); err != nil {
		return false
	}
	if text == "" {
		return true
	}
	data, err := clipboard.Read(context.Background(), clipboard.FmtText)
	return err == nil && bytes.Equal(data, []byte(text))
}

func read(f Format) ([]byte, error) {
	if !ready() {
		return nil, ErrUnsupported
	}
	var format clipboard.Format
	switch f {
	case FormatText:
		format = clipboard.FmtText
	case FormatImage:
		format = clipboard.FmtImage
	default:
		return nil, ErrEmpty
	}
	data, err := clipboard.Read(context.Background(), format)
	if errors.Is(err, clipboard.ErrNoData) || (err == nil && data == nil) {
		return nil, ErrEmpty
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}
