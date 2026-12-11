package docker

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// One tick of the daemon's stats payload, cgroup v1 shape with cache.
const statsTickV1 = `{
  "read": "2026-12-11T10:00:00.000000000Z",
  "precpu_stats": {"cpu_usage": {"total_usage": 1000000000}, "system_cpu_usage": 10000000000, "online_cpus": 2},
  "cpu_stats": {"cpu_usage": {"total_usage": 2000000000}, "system_cpu_usage": 12000000000, "online_cpus": 2},
  "memory_stats": {"usage": 104857600, "limit": 209715200, "stats": {"cache": 4194304}},
  "networks": {"eth0": {"rx_bytes": 1000, "tx_bytes": 2000}},
  "blkio_stats": {"io_service_bytes_recursive": [{"op": "Read", "value": 512}, {"op": "Write", "value": 256}]},
  "pids_stats": {"current": 7},
  "name": "/api"
}`

// cgroup v2 shape: no cache key, inactive_file instead.
const statsTickV2 = `{
  "read": "2026-12-11T10:00:00.000000000Z",
  "precpu_stats": {"cpu_usage": {"total_usage": 0}, "system_cpu_usage": 0, "online_cpus": 4},
  "cpu_stats": {"cpu_usage": {"total_usage": 0}, "system_cpu_usage": 0, "online_cpus": 4},
  "memory_stats": {"usage": 5000000, "limit": 10000000, "stats": {"inactive_file": 1000000}},
  "pids_stats": {"current": 1},
  "name": "/db"
}`

func TestDecodeStatsCPUAndMemory(t *testing.T) {
	tick, ok := decodeStats([]byte(statsTickV1))
	require.True(t, ok)

	// cpu_delta 1e9 / system_delta 2e9 * 2 cpus * 100 = 100%
	assert.InDelta(t, 100.0, tick.CPUPercent, 0.001)
	// usage - cache = 100 MiB
	assert.Equal(t, uint64(100663296), tick.MemUsage)
	assert.Equal(t, uint64(209715200), tick.MemLimit)
	assert.InDelta(t, 48.0, tick.MemPercent, 0.1)
	assert.Equal(t, uint64(1000), tick.NetRx)
	assert.Equal(t, uint64(2000), tick.NetTx)
	assert.Equal(t, uint64(512), tick.BlockRead)
	assert.Equal(t, uint64(256), tick.BlockWrite)
	assert.Equal(t, uint64(7), tick.PIDs)
	assert.Equal(t, "api", tick.Name, "the leading slash is trimmed")
}

func TestDecodeStatsCgroupV2(t *testing.T) {
	tick, ok := decodeStats([]byte(statsTickV2))
	require.True(t, ok)

	assert.InDelta(t, 0.0, tick.CPUPercent, 0.001, "no deltas yet means no CPU percentage")
	assert.Equal(t, uint64(4000000), tick.MemUsage, "inactive_file is subtracted")
	assert.InDelta(t, 40.0, tick.MemPercent, 0.001)
}

func TestDecodeStatsMalformed(t *testing.T) {
	_, ok := decodeStats([]byte("not json"))
	assert.False(t, ok)
}

func TestStatsFields(t *testing.T) {
	tick, _ := decodeStats([]byte(statsTickV1))
	fields := tick.Fields()

	assert.Equal(t, "docker_stats", fields["metric"])
	assert.Equal(t, "api", fields["container"])
	assert.Equal(t, uint64(7), fields["pids"])
	assert.Equal(t, 100.0, fields["cpu_percent"])
	assert.Equal(t, 48.0, fields["mem_percent"])
	assert.Contains(t, fields["time"], "2026-12-11")
}

func TestRound2(t *testing.T) {
	assert.Equal(t, 42.13, round2(42.129999))
	assert.Equal(t, 0.0, round2(0))
}
