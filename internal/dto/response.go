package dto

import (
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

// Fail builds the error response {code, message, data: ErrorData}.
func Fail(apiErr *apperr.APIError) Response {
	return Response{Status: apiErr.Status, Data: ErrorData{Retryable: apiErr.Retryable, RetryAt: apiErr.RetryAt}}
}
