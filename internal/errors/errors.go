// Package errors defines the wire error (contracts/types.md) shared by every
// layer: services return it, handlers and the WebSocket layer encode it.
package errors

import (
	"errors"
	"log/slog"
	"syscall"
	"time"
)

type ApiErrCode int

const (
	ApiErrCodeOK                  ApiErrCode = 0 // success; not an error
	ApiErrCodeUnauthenticated     ApiErrCode = 10000
	ApiErrCodeNotMember           ApiErrCode = 10001
	ApiErrCodeBanned              ApiErrCode = 10002
	ApiErrCodeInvalidInvite       ApiErrCode = 10003
	ApiErrCodeInviteUsed          ApiErrCode = 10004
	ApiErrCodeRoomNotFound        ApiErrCode = 10005
	ApiErrCodeRoomDestroyed       ApiErrCode = 10006
	ApiErrCodeUploadBusy          ApiErrCode = 10007
	ApiErrCodeFileTooLarge        ApiErrCode = 10008
	ApiErrCodeRoomQuotaExceeded   ApiErrCode = 10009
	ApiErrCodeDiskFull            ApiErrCode = 10010
	ApiErrCodeTextTooLong         ApiErrCode = 10011
	ApiErrCodeForbidden           ApiErrCode = 10012
	ApiErrCodeElectionInProgress  ApiErrCode = 10013
	ApiErrCodeInternal            ApiErrCode = 10014
	ApiErrCodeInvalidRequest      ApiErrCode = 10015
	ApiErrCodeInvalidOrigin       ApiErrCode = 10016
	ApiErrCodeUploadBatchNotFound ApiErrCode = 10017
	ApiErrCodeUploadItemBusy      ApiErrCode = 10018
	ApiErrCodeUploadOutOfOrder    ApiErrCode = 10019
	ApiErrCodeInvalidConnection   ApiErrCode = 10020
	ApiErrCodeElectionStale       ApiErrCode = 10021
	ApiErrCodeAlreadyVoted        ApiErrCode = 10022
	ApiErrCodeNotEligible         ApiErrCode = 10023
	ApiErrCodeStorageUnavailable  ApiErrCode = 10024
	ApiErrCodeIdempotencyConflict ApiErrCode = 10025
	ApiErrCodeNotFound            ApiErrCode = 10026
)

func (e ApiErrCode) String() string {
	switch e {
	case ApiErrCodeOK:
		return "OK"
	case ApiErrCodeUnauthenticated:
		return "Unauthenticated"
	case ApiErrCodeNotMember:
		return "Not Member"
	case ApiErrCodeBanned:
		return "Banned"
	case ApiErrCodeInvalidInvite:
		return "Invalid Invite"
	case ApiErrCodeInviteUsed:
		return "Invite Used"
	case ApiErrCodeRoomNotFound:
		return "Room Not Found"
	case ApiErrCodeRoomDestroyed:
		return "Room Destroyed"
	case ApiErrCodeUploadBusy:
		return "Upload Busy"
	case ApiErrCodeFileTooLarge:
		return "File Too Large"
	case ApiErrCodeRoomQuotaExceeded:
		return "Room Quota Exceeded"
	case ApiErrCodeDiskFull:
		return "Disk Full"
	case ApiErrCodeTextTooLong:
		return "Text Too Long"
	case ApiErrCodeForbidden:
		return "Forbidden"
	case ApiErrCodeElectionInProgress:
		return "Election In Progress"
	case ApiErrCodeInternal:
		return "Internal"
	case ApiErrCodeInvalidRequest:
		return "Invalid Request"
	case ApiErrCodeInvalidOrigin:
		return "Invalid Origin"
	case ApiErrCodeUploadBatchNotFound:
		return "Upload Batch Not Found"
	case ApiErrCodeUploadItemBusy:
		return "Upload Item Busy"
	case ApiErrCodeUploadOutOfOrder:
		return "Upload Out of Order"
	case ApiErrCodeInvalidConnection:
		return "Invalid Connection"
	case ApiErrCodeElectionStale:
		return "Election Stale"
	case ApiErrCodeAlreadyVoted:
		return "Already Voted"
	case ApiErrCodeNotEligible:
		return "Not Eligible"
	case ApiErrCodeStorageUnavailable:
		return "Storage Unavailable"
	case ApiErrCodeIdempotencyConflict:
		return "Idempotency Conflict"
	case ApiErrCodeNotFound:
		return "Not Found"
	default:
		return "Unknown"
	}
}

// Status is the code and message pair every response carries: HTTP response
// bodies (dto.Response) and errors (APIError) embed it.
type Status struct {
	Code    ApiErrCode `json:"code"`
	Message string     `json:"message"`
}

// OK is the Status of a successful response.
var OK = Status{Code: ApiErrCodeOK, Message: "success"}

// APIError is the wire error (contracts/types.md) and also the Go error returned by service
// operations that should reach clients.
type APIError struct {
	Status
	Retryable bool       `json:"retryable"`
	RetryAt   *time.Time `json:"retry_at"`
}

func (e *APIError) Error() string { return e.Message }

var retryableCodes = map[ApiErrCode]bool{
	ApiErrCodeInternal:           true,
	ApiErrCodeUploadItemBusy:     true,
	ApiErrCodeStorageUnavailable: true,
}

// Err builds an APIError with the contract's retryable flag for code.
func Err(code ApiErrCode, msg string) *APIError {
	return &APIError{Status: Status{Code: code, Message: msg}, Retryable: retryableCodes[code]}
}

// AsAPIError converts any error to a wire error; unknown errors become internal.
func AsAPIError(err error) *APIError {
	if e, ok := errors.AsType[*APIError](err); ok {
		return e
	}
	return Err(ApiErrCodeInternal, "服务暂时不可用")
}

// ForClient is AsAPIError for an error about to be answered (HTTP response or
// WebSocket command.error); internal and storage failures are logged with
// their cause, which the client never sees.
func ForClient(err error) *APIError {
	e := AsAPIError(err)
	if e.Code == ApiErrCodeInternal || e.Code == ApiErrCodeStorageUnavailable {
		slog.Error("request failed", "code", e.Code.String(), "err", err)
	}
	return e
}

var (
	ErrNotMember           = func() *APIError { return Err(ApiErrCodeNotMember, "你不是该会话成员") }
	ErrRoomNotFound        = func() *APIError { return Err(ApiErrCodeRoomNotFound, "会话不存在或已结束") }
	ErrRoomDestroyed       = func() *APIError { return Err(ApiErrCodeRoomDestroyed, "会话已结束") }
	ErrInvalid             = func(msg string) *APIError { return Err(ApiErrCodeInvalidRequest, msg) }
	ErrForbidden           = func() *APIError { return Err(ApiErrCodeForbidden, "无权执行该操作") }
	ErrElecting            = func() *APIError { return Err(ApiErrCodeElectionInProgress, "所有权竞选中，管理操作暂停") }
	ErrFileTooLarge        = func() *APIError { return Err(ApiErrCodeFileTooLarge, "文件超过单文件上限") }
	ErrIdempotencyConflict = func() *APIError { return Err(ApiErrCodeIdempotencyConflict, "该消息标识已用于不同内容") }
)

// Storage maps a persistence failure to storage_unavailable while keeping the
// cause for logs. API errors and nil pass through unchanged.
func Storage(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*APIError](err); ok {
		return err
	}
	return &wrappedErr{api: Err(ApiErrCodeStorageUnavailable, "存储暂时不可用"), cause: err}
}

// wrappedErr keeps the internal cause for logs while clients see api.
type wrappedErr struct {
	api   *APIError
	cause error
}

func (e *wrappedErr) Error() string { return e.api.Code.String() + ": " + e.cause.Error() }
func (e *wrappedErr) As(target any) bool {
	if p, ok := target.(**APIError); ok {
		*p = e.api
		return true
	}
	return false
}
func (e *wrappedErr) Unwrap() error { return e.cause }

// File maps a file system failure: a full disk is not retryable.
func File(err error) *APIError {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return Err(ApiErrCodeDiskFull, "服务器磁盘已满")
	}
	return Err(ApiErrCodeStorageUnavailable, "存储暂时不可用")
}
