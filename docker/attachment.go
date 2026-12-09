package docker

import "time"

// Attachment is one container log stream Logdy is following. It is the wire
// representation the web UI reads, so the JSON field names are part of the API.
type Attachment struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Image string `json:"image"`
	State string `json:"state"`

	// Follow says whether the stream keeps running or stops after the stored
	// history is read.
	Follow bool `json:"follow"`
	// Tail is the requested number of historical lines (AllLogs for all).
	Tail int `json:"tail"`

	StartedAt time.Time `json:"started_at"`
	// EndedAt is set when the stream stopped; Streaming is false from then on.
	EndedAt *time.Time `json:"ended_at,omitempty"`
	// Messages counts the lines produced into Logdy's buffer.
	Messages int64 `json:"messages"`
	// Error is the reason the stream stopped, when it did not stop because the
	// container stopped writing.
	Error string `json:"error,omitempty"`
	// Streaming reports whether Logdy is still reading the container.
	Streaming bool `json:"streaming"`
}

// Failure explains why one requested container could not be attached.
type Failure struct {
	Ref   string `json:"ref"`
	Error string `json:"error"`
}

// AttachResult is the outcome of attaching to a set of containers: partial
// success is normal, a typo in one name must not stop the others.
type AttachResult struct {
	Attached []Attachment `json:"attached"`
	Failed   []Failure    `json:"failed"`
}
