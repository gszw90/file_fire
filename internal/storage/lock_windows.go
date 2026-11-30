package storage

import (
	"os"

	"golang.org/x/sys/windows"
)

const lockSize = 1

func tryLockFile(file *os.File) error {
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	return windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, lockSize, 0, &windows.Overlapped{})
}

func closeLockFile(file *os.File) {
	// 显式解锁，允许关闭后立即重开。
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, lockSize, 0, &windows.Overlapped{})
	_ = file.Close()
}
