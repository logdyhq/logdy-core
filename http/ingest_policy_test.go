package http

import (
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func labeled(ts int64, source string) Message {
	return Message{
		Id:      "id",
		Content: "line",
		Mtype:   MessageTypeStdout,
		Ts:      ts,
		Origin:  &MessageOrigin{Source: source},
	}
}

// The load policy applies to source-labelled records: a misparsed relative
// timestamp is restamped with arrival time (one 1970 record drags the chart
// across decades), and records older than the age limit never load.
func TestIngestPolicyOnLabeledRecords(t *testing.T) {
	ch := make(chan Message, 8)
	// small maxItems keeps the test focused; age limit 30 days
	clients := NewClientsWithLimits(ch, 100, 0, 0.5, 30*24*time.Hour, 20)

	// 1970-01-15: kernel uptime seconds misparsed as epoch
	ch <- labeled(1234567000, "dmesg")
	// a record from the deep past: dropped outright
	ch <- labeled(time.Now().Add(-60*24*time.Hour).UnixMilli(), "journald")
	// an ordinary fresh record
	ch <- labeled(time.Now().UnixMilli(), "nginx")
	// an unlabelled record with an old timestamp: the policy is per source
	ch <- labeled(time.Now().Add(-60*24*time.Hour).UnixMilli(), "")

	require.Eventually(t, func() bool {
		clients.ringMu.RLock()
		defer clients.ringMu.RUnlock()
		return clients.ring.Len() == 3
	}, 5*time.Second, 10*time.Millisecond)

	clients.ringMu.RLock()
	defer clients.ringMu.RUnlock()
	sources := map[string]int64{}
	clients.ring.Range(func(m Row, _ int) bool {
		if origin := clients.originOf(m.OriginID); origin != nil && origin.Source != "" {
			sources[origin.Source] = m.Ts
		}
		return false
	})

	assert.Greater(t, sources["dmesg"], int64(minSaneTsMs), "the 1970 record was restamped")
	assert.NotContains(t, sources, "journald", "the 60-day-old record never loaded")
	assert.Contains(t, sources, "nginx")
}

// Detaching a source purges its records from the buffer.
func TestPurgeSourceRemovesItsRecords(t *testing.T) {
	ch := make(chan Message, 8)
	clients := NewClientsWithLimits(ch, 100, 0, 0.5, 0, 20)

	now := time.Now().UnixMilli()
	for i := 0; i < 5; i++ {
		ch <- labeled(now, "pm2")
		ch <- labeled(now, "keep")
	}

	require.Eventually(t, func() bool {
		clients.ringMu.RLock()
		defer clients.ringMu.RUnlock()
		return clients.ring.Len() == 10
	}, 5*time.Second, 10*time.Millisecond)

	assert.Equal(t, 5, clients.PurgeSource("pm2"))

	clients.ringMu.RLock()
	defer clients.ringMu.RUnlock()
	assert.Equal(t, 5, clients.ring.Len(), "only the detached source's records went")
	clients.ring.Range(func(m Row, _ int) bool {
		origin := clients.originOf(m.OriginID)
		require.NotNil(t, origin)
		assert.Equal(t, "keep", origin.Source)
		return false
	})
}
