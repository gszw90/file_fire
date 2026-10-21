package dto

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	apperr "file_fire/internal/errors"
)

// Response is the body of every JSON API response: the code and message of
// apperr.Status plus data. The HTTP status is always 200; clients check code
// (0 = success). Data may be null.
type Response struct {
	apperr.Status
	Data any `json:"data"`
}

// ErrorData is the data of an error response.
type ErrorData struct {
	Retryable bool       `json:"retryable"`
	RetryAt   *time.Time `json:"retry_at"`
}

// OK builds the success response {code: 0, message: "success", data}.
func OK(data any) Response {
	return Response{Status: apperr.OK, Data: data}
}

// Fail builds the error response {code, message, data: ErrorData} for err;
// internal and storage failures are logged with their cause.
func Fail(err error) Response {
	e := apperr.AsAPIError(err)
	if e.Code == apperr.ApiErrCodeInternal || e.Code == apperr.ApiErrCodeStorageUnavailable {
		slog.Error("request failed", "code", e.Code.String(), "err", err)
	}
	return Response{Status: e.Status, Data: ErrorData{Retryable: e.Retryable, RetryAt: e.RetryAt}}
}

// WriteError writes Fail(err) on a plain http.ResponseWriter (outside gin,
// e.g. the WebSocket handshake).
func WriteError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(Fail(err))
}
