package errors

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestDiskFullIsNotRetryable(t *testing.T) {
	e := AsAPIError(File(&os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}))
	if e.Code != ApiErrCodeDiskFull || e.Retryable {
		t.Fatalf("ENOSPC → %+v", e)
	}
	if e := AsAPIError(File(os.ErrPermission)); e.Code != ApiErrCodeStorageUnavailable || !e.Retryable {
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

func TestFileErrorKeepsCause(t *testing.T) {
	cause := &os.PathError{Op: "sync", Path: "room", Err: os.ErrPermission}
	err := File(cause)
	if !errors.Is(err, cause) {
		t.Fatalf("missing file error cause: %v", err)
	}
	got := AsAPIError(err)
	if got.Code != ApiErrCodeStorageUnavailable || got.Message != "存储暂时不可用" {
		t.Fatalf("client error: %+v", got)
	}
}
