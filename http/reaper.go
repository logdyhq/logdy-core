package http

import (
	"time"

	"github.com/logdyhq/logdy-core/utils"
)

// The buffer reaper: an instance nobody reads should not hold a loaded
// window's memory forever. After a period without a data read the buffer is
// cleared; the sources stay attached and keep following, so what arrives next
// fills the buffer again. The reaper is on by default (--source-reaper): the
// reads of the records, facets, histogram and signatures restart its
// countdown, the sources API's attach counts as deliberate use, and a source
// load in progress holds it off (a backfill is not idle time).

// DEFAULT_REAPER_IDLE is how long the buffer waits without a read before the
// reaper clears it.
const DEFAULT_REAPER_IDLE = 10 * time.Minute

// SetReaper turns the reaper on: after idle without a data read the buffer is
// cleared. busy (optional) reports a source load in progress, which counts as
// activity and is never cleared under. A zero idle means DEFAULT_REAPER_IDLE;
// enabled=false or a negative idle leaves the reaper off.
func (c *ClientsStruct) SetReaper(enabled bool, idle time.Duration, busy func() bool) {
	if c == nil || !enabled || idle < 0 {
		return
	}
	if idle == 0 {
		idle = DEFAULT_REAPER_IDLE
	}
	if !c.reaperIdle.CompareAndSwap(0, int64(idle)) {
		return // one reaper per instance
	}
	c.lastQuery.Store(time.Now().UnixNano())
	go c.reapLoop(idle, busy)
}

// NoteQuery restarts the reaper's countdown: a data read just happened. The
// sources API's attach and detach call it too — they are deliberate use of
// the buffer.
func (c *ClientsStruct) NoteQuery() {
	if c == nil || c.reaperIdle.Load() == 0 {
		return
	}
	c.lastQuery.Store(time.Now().UnixNano())
}

func (c *ClientsStruct) reapLoop(idle time.Duration, busy func() bool) {
	interval := idle / 4
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for range ticker.C {
		if time.Since(time.Unix(0, c.lastQuery.Load())) < idle {
			continue
		}
		if busy != nil && busy() {
			// a backfill is running: that is not idle time, and clearing the
			// rows it has just loaded would drop the load's work
			c.lastQuery.Store(time.Now().UnixNano())
			continue
		}
		c.reap()
	}
}

// reap clears the buffer once, when the idle countdown has run out. The
// countdown restarts from the pass, so records that arrive while nobody
// watches accumulate for one idle window and are released in the next pass
// instead of being dropped as they come.
func (c *ClientsStruct) reap() bool {
	cleared := false
	if info := c.Window(); info.Count > 0 {
		utils.Logger.WithFields(map[string]any{
			"records": info.Count,
			"bytes":   info.Bytes,
			"idle":    c.reaperIdle.Load() / int64(time.Second),
		}).Info("reaper: cleared the idle buffer")
		c.Reset()
		cleared = true
	}
	c.lastQuery.Store(time.Now().UnixNano())
	return cleared
}

// reaperRunning reports whether the reaper loop is on.
func (c *ClientsStruct) reaperRunning() bool {
	return c != nil && c.reaperIdle.Load() != 0
}
