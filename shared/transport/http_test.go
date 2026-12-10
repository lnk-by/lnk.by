package transport

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/lnk.by/shared/service"
	"github.com/stretchr/testify/assert"
)

func TestStatusFor(t *testing.T) {
	assert.Equal(t, http.StatusOK, StatusFor(nil))
	assert.Equal(t, http.StatusBadRequest, StatusFor(service.ErrInvalidInput))
	assert.Equal(t, http.StatusBadRequest, StatusFor(service.ErrValidation))
	assert.Equal(t, http.StatusNotFound, StatusFor(service.ErrNotFound))
	assert.Equal(t, http.StatusConflict, StatusFor(service.ErrConflict))
	assert.Equal(t, http.StatusForbidden, StatusFor(service.ErrForbidden))
	assert.Equal(t, http.StatusInternalServerError, StatusFor(errors.New("unexpected")))

	// wrapped sentinels must still map (errors.Is traverses the chain)
	assert.Equal(t, http.StatusNotFound, StatusFor(fmt.Errorf("retrieving X: %w", service.ErrNotFound)))
}

func TestRespondSuccessWithValue(t *testing.T) {
	status, body := Respond(http.StatusCreated, map[string]string{"key": "abc"}, nil)
	assert.Equal(t, http.StatusCreated, status)
	assert.JSONEq(t, `{"key":"abc"}`, body)
}

func TestRespondSuccessNilValue(t *testing.T) {
	status, body := Respond(http.StatusNoContent, nil, nil)
	assert.Equal(t, http.StatusNoContent, status)
	assert.Equal(t, "", body)
}

func TestRespondError(t *testing.T) {
	status, body := Respond(http.StatusOK, nil, fmt.Errorf("bad request: %w", service.ErrValidation))
	assert.Equal(t, http.StatusBadRequest, status)
	assert.JSONEq(t, `{"error":"bad request: validation failed"}`, body)
}

func TestRespondErrorIgnoresSuccessStatus(t *testing.T) {
	// a non-nil error always wins over successStatus
	status, _ := Respond(http.StatusCreated, nil, service.ErrNotFound)
	assert.Equal(t, http.StatusNotFound, status)
}
