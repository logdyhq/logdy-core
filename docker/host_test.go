package docker

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseHost(t *testing.T) {
	t.Run("unix socket", func(t *testing.T) {
		host, err := ParseHost("unix:///var/run/docker.sock")
		require.NoError(t, err)

		assert.Equal(t, "unix", host.Network)
		assert.Equal(t, "/var/run/docker.sock", host.Addr)
		assert.Equal(t, "http://docker", host.URL)
		assert.True(t, host.Valid())
		assert.NoError(t, host.Error())
	})

	t.Run("bare socket path", func(t *testing.T) {
		host, err := ParseHost("/tmp/docker.sock")
		require.NoError(t, err)
		assert.Equal(t, "unix", host.Network)
		assert.Equal(t, "/tmp/docker.sock", host.Addr)
	})

	t.Run("tcp", func(t *testing.T) {
		host, err := ParseHost("tcp://10.0.0.5:2375")
		require.NoError(t, err)

		assert.Equal(t, "tcp", host.Network)
		assert.Equal(t, "10.0.0.5:2375", host.Addr)
		assert.Equal(t, "http://10.0.0.5:2375", host.URL)
	})

	t.Run("http is treated as tcp", func(t *testing.T) {
		host, err := ParseHost("http://127.0.0.1:2375")
		require.NoError(t, err)

		assert.Equal(t, "tcp", host.Network)
		assert.Equal(t, "http://127.0.0.1:2375", host.URL)
	})

	t.Run("bare host and port", func(t *testing.T) {
		host, err := ParseHost("127.0.0.1:2375")
		require.NoError(t, err)

		assert.Equal(t, "tcp", host.Network)
		assert.Equal(t, "http://127.0.0.1:2375", host.URL)
	})

	t.Run("empty means the local socket", func(t *testing.T) {
		host, err := ParseHost("")
		require.NoError(t, err)

		assert.Equal(t, DefaultHost, host.Raw)
		assert.Equal(t, "/var/run/docker.sock", host.Addr)
	})

	t.Run("unsupported schemes say what is missing", func(t *testing.T) {
		cases := map[string]string{
			"https://docker.example.com": "TLS",
			"ssh://user@host":            "ssh",
			"npipe:////./pipe/docker":    "Windows named pipe",
		}

		for raw, expected := range cases {
			_, err := ParseHost(raw)
			require.Error(t, err, raw)
			assert.Contains(t, err.Error(), expected, raw)
		}
	})

	t.Run("invalid values are rejected", func(t *testing.T) {
		for _, raw := range []string{"unix://", "tcp://", "://bad", "http://"} {
			_, err := ParseHost(raw)
			assert.Error(t, err, raw)
		}
	})
}

func TestResolveHost(t *testing.T) {
	t.Run("flag wins over the environment", func(t *testing.T) {
		t.Setenv(HostEnv, "tcp://from-env:2375")

		host := ResolveHost("unix:///custom.sock")
		require.True(t, host.Valid())

		assert.Equal(t, "/custom.sock", host.Addr)
	})

	t.Run("environment is used when the flag is empty", func(t *testing.T) {
		t.Setenv(HostEnv, "tcp://from-env:2375")

		host := ResolveHost("")
		require.True(t, host.Valid())

		assert.Equal(t, "from-env:2375", host.Addr)
	})

	t.Run("default socket when nothing is configured", func(t *testing.T) {
		t.Setenv(HostEnv, "")

		host := ResolveHost("")
		require.True(t, host.Valid())

		assert.Equal(t, "/var/run/docker.sock", host.Addr)
	})

	t.Run("an invalid value is carried instead of dropped", func(t *testing.T) {
		host := ResolveHost("ssh://host")

		assert.False(t, host.Valid())
		require.Error(t, host.Error())
		assert.Contains(t, host.Error().Error(), "ssh")
		assert.Equal(t, "ssh://host", host.String())
	})
}

func TestHostString(t *testing.T) {
	host, err := ParseHost("tcp://127.0.0.1:2375")
	require.NoError(t, err)

	assert.True(t, strings.HasPrefix(host.String(), "tcp://"))
}
