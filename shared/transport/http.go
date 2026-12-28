// Package transport maps the service layer's typed domain results and errors to
// an HTTP status code and a JSON body. It is the single place that knows about
// HTTP/JSON, keeping the service layer transport-free. Each concrete transport
// (the Lambda adapter, the gin server) wraps Respond into its own response type.
package transport

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/lnk.by/shared/service"
)

// StatusFor maps a domain error to an HTTP status code.
func StatusFor(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, service.ErrInvalidInput), errors.Is(err, service.ErrValidation):
		return http.StatusBadRequest
	case errors.Is(err, service.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, service.ErrConflict):
		return http.StatusConflict
	case errors.Is(err, service.ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, service.ErrUnsafeURL):
		return http.StatusUnprocessableEntity
	case errors.Is(err, service.ErrTooLarge):
		return http.StatusRequestEntityTooLarge
	default:
		return http.StatusInternalServerError
	}
}

// Respond turns a (value, error) result into an HTTP (status, jsonBody) pair.
// On error the status comes from StatusFor and the body is {"error": "..."}.
// On success the status is successStatus (e.g. 200/201/204) and the body is the
// JSON-encoded value, or empty when value is nil (e.g. a 204 delete).
func Respond(successStatus int, value any, err error) (int, string) {
	if err != nil {
		return StatusFor(err), errorBody(err.Error())
	}
	if value == nil {
		return successStatus, ""
	}
	body, mErr := json.Marshal(value)
	if mErr != nil {
		return http.StatusInternalServerError, errorBody("failed to marshal response")
	}
	return successStatus, string(body)
}

func errorBody(message string) string {
	body, _ := json.Marshal(map[string]string{"error": message})
	return string(body)
}
