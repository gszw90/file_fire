package errors

import (
	"os"
	"syscall"
	"testing"
)

func TestDiskFullIsNotRetryable(t *testing.T) {
	e := File(&os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC})
	if e.Code != ApiErrCodeDiskFull || e.Retryable {
		t.Fatalf("ENOSPC → %+v", e)
	}
	if e := File(os.ErrPermission); e.Code != ApiErrCodeStorageUnavailable || !e.Retryable {
		t.Fatalf("EPERM → %+v", e)
	}
	if Err(ApiErrCodeFileTooLarge, "").Code.String() != "File Too Large" {
		t.Fatal("file_too_large mapping")
	}
}

func TestStorageKeepsAPIErrors(t *testing.T) {
	if Storage(nil) != nil {
		t.Fatal("nil must stay nil")
	}
	if e := AsAPIError(Storage(os.ErrClosed)); e.Code != ApiErrCodeStorageUnavailable {
		t.Fatalf("plain error → %+v", e)
	}
	if e := AsAPIError(Storage(ErrNotMember())); e.Code != ApiErrCodeNotMember {
		t.Fatalf("api error → %+v", e)
	}
}
