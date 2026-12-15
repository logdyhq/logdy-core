package http

import (
	"encoding/json"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
)

// The row followers' shared pipeline: the ingest appends the rendered record
// to one shared buffer; hubFlushLoop swaps it out every window, marshals each
// batch once and hands the same bytes to every following row client. Before,
// each client buffered its own rows and its writer marshaled the same batch
// again, so N followers cost N marshals of identical rows.
//
// A follower whose queue is full drops the batch (counted per client); its
// HTTP cursor catches up where the live stream skipped. The Web UI's signal
// clients are not row followers — they only get noteSignal and never touch
// this buffer.

// hubFlushLoop is started once with the delivery loop.
func (c *ClientsStruct) hubFlushLoop(window time.Duration) {
	if window <= 0 {
		window = time.Duration(defaultBulkWindowMs) * time.Millisecond
	}

	for {
		time.Sleep(window)
		c.flushHub()
	}
}

// flushHub swaps the shared row buffer out, marshals each batch once and
// hands the same bytes to every following row client.
func (c *ClientsStruct) flushHub() {
	c.hubMu.Lock()
	if len(c.hubBuf) == 0 {
		c.hubMu.Unlock()
		return
	}
	pending := c.hubBuf
	c.hubBuf = nil
	c.hubMu.Unlock()

	// the followers at flush time: a client paused mid-window simply
	// misses these batches and resumes from the ring through its cursor
	var followers []*Client
	for _, cl := range c.deliveryTargets() {
		if !cl.signal && cl.following.Load() {
			followers = append(followers, cl)
		}
	}
	if len(followers) == 0 {
		return
	}

	for i := 0; i < len(pending); i += FLUSH_BUFFER_SIZE {
		end := i + FLUSH_BUFFER_SIZE
		if end > len(pending) {
			end = len(pending)
		}
		batch := pending[i:end]
		bulk := models.MessageBulk{
			BaseMessage: models.BaseMessage{
				MessageType: models.MessageTypeLogBulk,
			},
			Messages: batch,
			Status:   c.Stats(),
		}
		payload, err := json.Marshal(bulk)
		if err != nil {
			utils.Logger.WithField("error", err).Error("Error while serializing message")
			continue
		}
		seq := batch[len(batch)-1].Seq

		// the same bytes to every follower: one marshal, N sends
		for _, cl := range followers {
			cl.deliverPayload(payload, seq, len(batch))
		}
	}
}

// deliverPayload hands one already-marshaled batch to a row client's writer.
// The send and the client's close are serialized so a closing connection can
// never be sent to; a full queue drops the batch for this follower only.
func (c *Client) deliverPayload(payload []byte, seq uint64, rows int) {
	c.deliverMu.Lock()
	defer c.deliverMu.Unlock()

	// a client paused after the hub took its followers snapshot discards the
	// batch: its cursor stays behind and the resume replays it from the ring
	if c.closed || c.payloadCh == nil || !c.following.Load() {
		return
	}
	select {
	case c.payloadCh <- payload:
		if seq > 0 {
			c.cursorSeq.Store(seq)
		}
	default:
		c.droppedRows.Add(int64(rows))
	}
}
