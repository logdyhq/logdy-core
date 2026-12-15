package http

import (
	"container/list"
	"sync"
)

// The read paths resolve the same referenced bodies over and over: a page
// build, a query scan's filter check, the live window the UI re-reads every
// second. Resolving a pinned body was a mutex, a pread, a fresh buffer and a
// string copy. This keeps the recently resolved bodies bounded (16 MB by
// default): the pin ids are monotonic, so an entry can never stand for another
// file's bytes.
//
// A cached body of a pin that was later invalidated (its file was truncated in
// place) is still the bytes that record was loaded from: serving the cache is
// truer to the record than a blank cell, and the entry ages out like any other.

const bodyCacheMaxBytes = 16 << 20

type bodyKey struct {
	pin uint32
	off int64
	len int32
}

type bodyCache struct {
	mu    sync.Mutex
	items map[bodyKey]*list.Element
	order *list.List // front: most recently used
	bytes int64
	max   int64
}

type bodyEntry struct {
	key  bodyKey
	body string
}

func newBodyCache(max int64) *bodyCache {
	return &bodyCache{items: map[bodyKey]*list.Element{}, order: list.New(), max: max}
}

func (c *bodyCache) get(key bodyKey) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	el, ok := c.items[key]
	if !ok {
		return "", false
	}
	c.order.MoveToFront(el)
	return el.Value.(*bodyEntry).body, true
}

func (c *bodyCache) put(key bodyKey, body string) {
	if int64(len(body)) > c.max {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if el, ok := c.items[key]; ok {
		c.order.MoveToFront(el)
		return
	}
	el := c.order.PushFront(&bodyEntry{key: key, body: body})
	c.items[key] = el
	c.bytes += int64(len(body))
	for c.bytes > c.max {
		tail := c.order.Back()
		if tail == nil {
			break
		}
		entry := tail.Value.(*bodyEntry)
		c.order.Remove(tail)
		delete(c.items, entry.key)
		c.bytes -= int64(len(entry.body))
	}
}

// reset drops every entry (the buffer is going away).
func (c *bodyCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = map[bodyKey]*list.Element{}
	c.order.Init()
	c.bytes = 0
}

func (c *bodyCache) size() (entries int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items), c.bytes
}
