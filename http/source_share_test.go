package http

import (
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMessageSourceKey(t *testing.T) {
	assert.Equal(t, "", messageSourceKey(models.Message{}.Row()), "no origin is ungrouped")
	assert.Equal(t, "", messageSourceKey(models.Message{Origin: &models.MessageOrigin{File: "/x.log"}}.Row()), "a file without a source label is ungrouped")
	assert.Equal(t, "nginx", messageSourceKey(models.Message{Origin: &models.MessageOrigin{Source: "nginx"}}.Row()))
}

// End to end through the clients registry: a chatty source cannot push a
// quiet source's records out of the buffer.
func TestSourceShareProtectsQuietSource(t *testing.T) {
	ch := make(chan models.Message, 64)
	clients := NewClientsWithBufferShare(ch, 10, 0, 0.5)

	msg := func(source, content string) models.Message {
		return models.Message{
			BaseMessage: models.BaseMessage{MessageType: "log"},
			Id:          content,
			Content:     content,
			Origin:      &models.MessageOrigin{Source: source},
			Ts:          time.Now().UnixMilli(),
		}
	}

	for i := 0; i < 5; i++ {
		ch <- msg("keep", "k"+string(rune('0'+i)))
	}
	for i := 0; i < 40; i++ {
		ch <- msg("chat", "c"+string(rune('0'+i%10)))
	}

	// ringMu guards the ring against the ingest goroutine, same as the
	// production read paths.
	counts := func() (keep, chat int) {
		clients.ringMu.RLock()
		defer clients.ringMu.RUnlock()
		clients.ring.Range(func(m models.Row, _ int) bool {
			switch m.Origin.Source {
			case "keep":
				keep++
			case "chat":
				chat++
			}
			return false
		})
		return keep, chat
	}

	require.Eventually(t, func() bool {
		clients.ringMu.RLock()
		defer clients.ringMu.RUnlock()
		return clients.ring.Len() == 10
	}, 5*time.Second, 10*time.Millisecond)

	keep, chat := counts()
	assert.Equal(t, 5, keep, "all quiet-source records survive the flood")
	assert.LessOrEqual(t, chat, 5, "the chatty source stays within its share")
}
