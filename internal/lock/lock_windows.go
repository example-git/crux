//go:build windows

package lock

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// retrySleep is the interval between non-blocking lock retries in the
// blocking File path.
const retrySleep = 100 * time.Millisecond

// lockOffset is the offset of the single byte every acquirer locks. Byte-range
// locks on Windows are mandatory: locking byte 0..MaxUint32 blocks readers from
// inspecting PID metadata written inside the lockfile. Locking a single byte
// at MaxInt64-1 keeps file contents readable while remaining mutually
// exclusive with both old and new releases.
const lockOffset uint64 = math.MaxInt64 - 1

func lockOverlapped() *windows.Overlapped {
	return &windows.Overlapped{
		Offset:     uint32(lockOffset & math.MaxUint32),
		OffsetHigh: uint32(lockOffset >> 32),
	}
}

func lockFile(ctx context.Context, f *os.File) (func(), error) {
	h := windows.Handle(f.Fd())
	for {
		ol := lockOverlapped()
		flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
		err := windows.LockFileEx(h, flags, 0, 1, 0, ol)
		if err == nil {
			return func() {
				ol := lockOverlapped()
				_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
			}, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) && !errors.Is(err, windows.ERROR_IO_PENDING) {
			return nil, fmt.Errorf("LockFileEx: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("acquire lock: %w", ctx.Err())
		case <-time.After(retrySleep):
		}
	}
}

func lockFileShared(ctx context.Context, f *os.File) (func(), error) {
	h := windows.Handle(f.Fd())
	for {
		ol := lockOverlapped()
		flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
		err := windows.LockFileEx(h, flags, 0, 1, 0, ol)
		if err == nil {
			return func() {
				ol := lockOverlapped()
				_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
			}, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) && !errors.Is(err, windows.ERROR_IO_PENDING) {
			return nil, fmt.Errorf("LockFileEx: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("acquire lock: %w", ctx.Err())
		case <-time.After(retrySleep):
		}
	}
}

func tryLockFile(f *os.File) (func(), error) {
	h := windows.Handle(f.Fd())
	ol := lockOverlapped()
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(h, flags, 0, 1, 0, ol); err != nil {
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
			return nil, ErrContended
		}
		return nil, fmt.Errorf("LockFileEx: %w", err)
	}
	return func() {
		ol := lockOverlapped()
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
	}, nil
}
