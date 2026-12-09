package models

import "time"

type Stats struct {
	MaxCount       int64     `json:"max_count"`
	Count          int       `json:"msg_count"`
	FirstMessageAt time.Time `json:"first_message_at"`
	LastMessageAt  time.Time `json:"last_message_at"`
	// TotalCount is every message ever buffered, including evicted ones. Count
	// alone cannot be used as a cursor because it stops growing at the cap.
	TotalCount uint64 `json:"total_count"`
	// DroppedCount is how many messages were evicted by the item or byte cap.
	DroppedCount uint64 `json:"dropped_count"`
	// BufferBytes is the accounted size of the retained messages.
	BufferBytes int64 `json:"buffer_bytes"`
}

type ClientStats struct {
	LastDeliveredId    string `json:"last_delivered_id"`
	LastDeliveredSeq   uint64 `json:"last_delivered_seq"`
	LastDeliveredIdIdx int    `json:"last_delivered_id_idx"`
	// number of messages the client is behind the tail
	// by tail we mean a recent message
	CountToTail int `json:"count_to_tail"`
}
