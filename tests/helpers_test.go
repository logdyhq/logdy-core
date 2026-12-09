package tests

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// e2eTimeout bounds every wait in this suite. It is deliberately generous:
// these tests run a real binary on a shared CI runner, where a 5 second budget
// that is fine locally is regularly too tight.
const e2eTimeout = 20 * time.Second

// freePort reserves an ephemeral TCP port and releases it, returning the number
// as a string. Tests used to hardcode 8475-8477, which made them fail when a
// previous run left a process behind (or when another test used the same port).
func freePort(t *testing.T) string {
	t.Helper()

	return freePorts(t, 1)[0]
}

// freePorts reserves n distinct ports at once: reserving them one by one can
// hand back the same port twice.
func freePorts(t *testing.T, n int) []string {
	t.Helper()

	listeners := make([]net.Listener, 0, n)
	ports := make([]string, 0, n)

	for i := 0; i < n; i++ {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		listeners = append(listeners, listener)
		ports = append(ports, fmt.Sprint(listener.Addr().(*net.TCPAddr).Port))
	}

	for _, listener := range listeners {
		require.NoError(t, listener.Close())
	}

	return ports
}
