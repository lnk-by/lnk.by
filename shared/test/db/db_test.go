package db

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPortTaken(t *testing.T) {
	// The tail of what pg_ctl prints when another process holds the port (seen in a parallel go test run).
	bind := errors.New(`could not start postgres using pg_ctl start -w -D data -o -p 46585:
    LOG:  could not bind IPv4 address "127.0.0.1": Address already in use
    FATAL:  could not create any TCP/IP sockets`)
	assert.True(t, portTaken(bind))
	assert.True(t, portTaken(fmt.Errorf("start: %w", bind)))
	assert.False(t, portTaken(errors.New("no version found matching 16.9.0")))
	assert.False(t, portTaken(nil))
}
