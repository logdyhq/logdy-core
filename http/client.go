package http

import (
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/logdyhq/logdy-core/columns"
	"github.com/logdyhq/logdy-core/contentstore"
	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/ring"
	"github.com/logdyhq/logdy-core/utils"

	. "github.com/logdyhq/logdy-core/models"
)

var Ch chan models.Message
var Clients *ClientsStruct

var BULK_WINDOW_MS int64 = 100

const defaultBulkWindowMs int64 = 100

var FLUSH_BUFFER_SIZE = 1000

// RECORD_OVERHEAD_BYTES is the accounting overhead charged per buffered message
// on top of its payload: the struct header plus the allocator's size-class
// rounding. Charging it keeps --buffer-size a statement about resident memory
// rather than about the sum of the log lines, which would under-count by
// roughly a third.
const RECORD_OVERHEAD_BYTES int64 = 96

// ORIGIN_OVERHEAD_BYTES is the extra accounting for a message that carries an
// origin pointer.
const ORIGIN_OVERHEAD_BYTES int64 = 64

// DEFAULT_BUFFER_BYTES is the default budget for the message buffer.
const DEFAULT_BUFFER_BYTES int64 = 32 << 20

// CLIENT_BATCH_QUEUE bounds how many flushed batches one follower may have
// waiting for its writer: a handful, not the thousands a stalled socket used
// to allow. A follower that falls behind loses the live rows and catches up
// over HTTP (its cursor is the seq), never stalling the ingest.
const CLIENT_BATCH_QUEUE = 8

type CursorStatus string

const CURSOR_STOPPED CursorStatus = "stopped"
const CURSOR_FOLLOWING CursorStatus = "following"

type Client struct {
	bufferOpMu sync.Mutex
	id         string
	done       chan struct{}
	ch         chan []Message
	buffer     []Message
	// flushWindow is captured when the client is created. Reading the package
	// level BULK_WINDOW_MS on every tick raced with configuration changes.
	flushWindow time.Duration

	// following says whether the delivery hands this client messages; buffer
	// is guarded by bufferOpMu. The flag is atomic: the funnel reads it per
	// record (a signal client stores no rows), the status handlers read it
	// while the delivery runs.
	following atomic.Bool
	// cursorSeq is the seq of the last message handed to this client. It is
	// atomic because status reads happen from HTTP handlers while the delivery
	// loop is running.
	cursorSeq atomic.Uint64
	closeOnce sync.Once

	// A signal client (the Web UI): the socket only says that records
	// arrived. No rows are buffered or rendered for it; the flush sends one
	// NewDataMessage carrying the newest seq and how many records it covers.
	signal       bool
	signalCh     chan models.NewDataMessage
	pendingSeq   atomic.Uint64
	pendingCount atomic.Int64
	// droppedRows counts the batches a lagging follower lost: its HTTP cursor
	// catches up where the live stream skipped.
	droppedRows atomic.Int64

	// payloadCh carries the row hub's already-marshaled batches: one marshal
	// for every follower. deliverMu serializes the sends with the close. A
	// signal client never gets a payload channel.
	payloadCh chan []byte
	deliverMu sync.Mutex
	closed    bool
}

// setCursor marks the client following or stopped.
func (c *Client) setCursor(s CursorStatus) { c.following.Store(s == CURSOR_FOLLOWING) }

// cursor is the client's delivery state.
func (c *Client) cursor() CursorStatus {
	if c.following.Load() {
		return CURSOR_FOLLOWING
	}
	return CURSOR_STOPPED
}

func (c *Client) handleMessage(m Message, force bool) {
	if !force && !c.following.Load() {
		utils.Logger.Debug("Client: Status stopped discarding message")
		return
	}
	c.buffer = append(c.buffer, m)
}

// flushBuffer hands the buffered rows to the writer without blocking: the
// queue is a handful of batches, so a follower whose socket stalled loses the
// live rows instead of holding the ingest (its HTTP cursor catches up).
func (c *Client) flushBuffer() {
	for i := 0; i < len(c.buffer); i += FLUSH_BUFFER_SIZE {
		end := i + FLUSH_BUFFER_SIZE
		if end > len(c.buffer) {
			end = len(c.buffer)
		}

		batch := c.buffer[i:end]
		select {
		case c.ch <- batch:
		default:
			c.droppedRows.Add(int64(len(batch)))
		}
	}
}

// noteSignal records one record for a signal client: nothing is stored, the
// next flush says that (and how much) arrived.
func (c *Client) noteSignal(m Message) {
	if !c.following.Load() {
		return
	}
	c.pendingSeq.Store(m.Seq)
	c.pendingCount.Add(1)
}

// flushSignal sends one NewDataMessage when records arrived since the last
// one. A signal already waiting in the channel stands for them as well: the
// counts stay pending and the next flush sends the newest state (the signal
// frames coalesce, the rows never travel).
func (c *Client) flushSignal() {
	count := c.pendingCount.Load()
	if count <= 0 || c.signalCh == nil {
		return
	}
	frame := models.NewDataMessage{
		BaseMessage: models.BaseMessage{MessageType: models.MessageTypeNewData},
		Seq:         c.pendingSeq.Load(),
		Count:       count,
	}
	select {
	case c.signalCh <- frame:
		c.pendingCount.Add(-count)
	default:
	}
}

func (c *Client) close() {
	c.closeOnce.Do(func() {
		c.done <- struct{}{}
	})
}

func (c *Client) waitForBufferDrain() {
	for {
		c.bufferOpMu.Lock()
		pending := len(c.buffer)
		c.bufferOpMu.Unlock()

		if pending == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Messages are delivered in bulks to avoid
// ddossing the client (browser) with too many messages produced
// in a very short timespan
func (c *Client) startBufferFlushLoop() {
	window := c.flushWindow
	if window <= 0 {
		window = time.Duration(defaultBulkWindowMs) * time.Millisecond
	}

	for {
		time.Sleep(window)
		select {
		case <-c.done:
			utils.Logger.Debug("Client: received done signal, quitting")
			// wake the writer: the payload channel is closed, the row
			// channel stays open for any in-flight tail batch
			c.deliverMu.Lock()
			c.closed = true
			if c.payloadCh != nil {
				close(c.payloadCh)
			}
			c.deliverMu.Unlock()
			defer close(c.done)
			defer close(c.ch)
			return
		default:
			if c.signal {
				c.flushSignal()
				continue
			}

			// Take the pending rows out under the lock and flush them after
			// it is released: the ingest only appends, it never waits for a
			// slow socket's writer.
			c.bufferOpMu.Lock()
			if len(c.buffer) == 0 {
				c.bufferOpMu.Unlock()
				continue
			}

			utils.Logger.WithField("count", len(c.buffer)).Debug("Client: Flushing buffer")
			if last := c.buffer[len(c.buffer)-1].Seq; last > 0 {
				c.cursorSeq.Store(last)
			}

			pending := c.buffer
			c.buffer = nil
			c.bufferOpMu.Unlock()

			c.flushRows(pending)
		}
	}
}

// flushRows hands one swapped-out buffer to the writer in batches.
func (c *Client) flushRows(rows []Message) {
	for i := 0; i < len(rows); i += FLUSH_BUFFER_SIZE {
		end := i + FLUSH_BUFFER_SIZE
		if end > len(rows) {
			end = len(rows)
		}
		batch := rows[i:end]
		select {
		case c.ch <- batch:
		default:
			c.droppedRows.Add(int64(len(batch)))
		}
	}
}

func NewClient() *Client {
	c := &Client{
		bufferOpMu: sync.Mutex{},
		// buffered: close() must not block when the flush loop was never
		// started (a signal client built directly, a test)
		done:        make(chan struct{}, 1),
		ch:          make(chan []Message, CLIENT_BATCH_QUEUE),
		payloadCh:   make(chan []byte, CLIENT_BATCH_QUEUE),
		flushWindow: time.Duration(BULK_WINDOW_MS) * time.Millisecond,
		id:          utils.RandStringRunes(6),
	}

	return c
}

// WindowInfo describes the messages a ClientsStruct currently retains: the seq
// range still available and how much has fallen off the back of the buffer.
type WindowInfo struct {
	Generation string `json:"generation"`
	FirstSeq   uint64 `json:"first_seq"`
	LastSeq    uint64 `json:"last_seq"`
	Count      int    `json:"count"`
	Bytes      int64  `json:"bytes"`
	Dropped    uint64 `json:"dropped"`
}

type ClientsStruct struct {
	started bool
	// mu guards the clients map and currentlyConnected.
	mu sync.Mutex
	// ringMu guards the message ring: producers (Start) push while readers
	// (client loads, peeks and log exports) scan it. It is never held while
	// acquiring a client's bufferOpMu, to keep the lock order acyclic.
	ringMu sync.RWMutex
	// statsMu guards the counters below; they are written by Start while HTTP
	// handlers read them via Stats(). Always acquired after ringMu, never before.
	statsMu  sync.Mutex
	mainChan <-chan Message
	clients  map[string]*Client
	ring     *ring.Buffer[models.Row]
	// facets is the facet arena backing the rows' facet ranges; guarded by
	// ringMu like the ring itself.
	facets facetRuns
	// epochBounds records which layout generation produced which seq range
	// (a layout reload is the only thing that moves it).
	epochBounds []epochBound
	// rowArenaCap is how many rows the current backing reservation holds: a
	// limit raise past it gets a fresh arena rather than a silent heap move.
	rowArenaCap int
	// origins interns origin objects to small ids: the row stores the id so
	// it stays pointer-free (and arena-able).
	origins  []*MessageOrigin
	originId map[*MessageOrigin]uint32
	// originLabels caches each interned origin's label: the origins facet
	// counts per row and the label is a string build (one entry per origin,
	// guarded by ringMu).
	originLabels []string
	// inline keeps the bodies (and non-numeric ids) of rows that carry them
	// in memory instead of the content store, keyed by seq.
	inline     map[uint64]*models.InlineBody
	generation string
	// tsSorted reports whether the buffered timestamps are non-decreasing, which
	// lets a time-bounded read binary-search the window instead of walking it. A
	// backdated or replayed feed clears it, and reads fall back to a full scan.
	// Guarded by ringMu.
	tsSorted     bool
	lastBuffedTs int64
	seq          atomic.Uint64
	// clientsSnapshot is what the delivery loop reads: a published copy of the
	// client list, replaced on join/leave. The ingest path must not take mu for
	// every message.
	clientsSnapshot    atomic.Pointer[[]*Client]
	currentlyConnected int
	// maxAgeMs drops source-labelled records older than this on the way in
	// (0 = no limit).
	maxAgeMs int64
	// content keeps record bodies outside the message buffer; nil means
	// bodies stay beside their records (tests, stdin without a store).
	content *contentstore.Store

	// chunkMu guards chunkBufs: the scan chunk buffers kept for reuse (see
	// eachRowChunk). Never held while walking the ring.
	chunkMu   sync.Mutex
	chunkBufs [][]models.Row

	// histStates caches the answer to one chart question (query + selection
	// + group) so refreshes evaluate only new records.
	histMu     sync.Mutex
	histStates map[string]*histState
	histOrder  []string

	// scans tracks each heavy read's progress for the UI. The set is fixed
	// (records, facets, histogram): tickScan runs per record, so it must not
	// take a mutex or a map lookup.
	scans scanSet
	// queryMemos hold the expression filter's verdicts per record, per query:
	// the three reads of a query share them instead of re-parsing every
	// record's JSON each time.
	queryMemoMu sync.Mutex
	queryMemos  map[string]*queryMemoEntry

	// facetCache memoises facets recomputed for records indexed by an older
	// layout, keyed by sequence number and tagged with the epoch they were
	// computed for. Without it every query re-runs the layout handlers for
	// every stale record — 5.5s over a 50k buffer — while the recompute only
	// ever needs to happen once per layout change.
	facetCacheMu sync.Mutex
	facetCache   map[uint64]facetCacheEntry
	// facetCacheLimit is the window size the last scans worked over: the
	// memo's ceiling follows it so a stale-layout window stays cached
	facetCacheLimit atomic.Int64
	// columnsLoader renders layout columns for messages delivered to clients. It
	// is an atomic pointer because the delivery loop starts before the loader is
	// attached.
	columnsLoader atomic.Pointer[columns.Loader]
	stats         Stats

	// the reaper: reaperIdle is 0 when off; lastQuery is the last data read
	// (or source attach), in unix nanoseconds.
	reaperIdle atomic.Int64
	lastQuery  atomic.Int64

	// the row followers' shared buffer: the ingest appends the rendered record
	// once, hubFlushLoop marshals each batch once for every follower.
	hubMu     sync.Mutex
	hubBuf    []Message
	hubWindow time.Duration

	// facetCountsMu guards the incremental facet-count states (one per
	// question: the sidebar asks the same one every tick).
	facetCountsMu    sync.Mutex
	facetCountStates map[string]*facetCountsState
	facetCountOrder  []string
	facetCountGen    atomic.Uint64

	// bodies caches the recently resolved pinned-source bodies: the reads scan
	// the same rows again and again (a page, a filter check, the live window).
	bodies *bodyCache
}

// NewClients starts a client registry whose buffer is bounded by item count
// only. Prefer NewClientsWithBuffer, which can also bound bytes.
func NewClients(msgs <-chan Message, maxCount int64) *ClientsStruct {
	return NewClientsWithBuffer(msgs, maxCount, 0)
}

// NewClientsWithBuffer starts a client registry whose buffer is bounded by both
// an item count and a byte budget (maxBytes <= 0 means no byte budget).
// Per-source eviction limits use the default share (DEFAULT_SOURCE_SHARE).
func NewClientsWithBuffer(msgs <-chan Message, maxCount int64, maxBytes int64) *ClientsStruct {
	return NewClientsWithBufferShare(msgs, maxCount, maxBytes, DEFAULT_SOURCE_SHARE)
}

// DEFAULT_SOURCE_SHARE is how much of the message buffer one source may hold
// before it starts rotating its own tail instead of evicting other sources'
// records. Without it a chatty container or file pushes the auth log out of
// the window — the dilution pitfall of mixing every source in one ring.
const DEFAULT_SOURCE_SHARE = 0.5

// The optional per-source load limits. Both default to 0 = unlimited: what
// loads is the user's choice, informed by the size and dates the picker
// shows. Set them to bound what one source can bring in.
const DEFAULT_SOURCE_MAX_LINES int64 = 0

const DEFAULT_SOURCE_MAX_AGE time.Duration = 0

// minSaneTsMs is 2001-01-01 in epoch millis. A record stamped before it is a
// misparsed relative timestamp (kernel uptime seconds become 1970 dates),
// not a real log from the past — it is restamped with the arrival time.
const minSaneTsMs = 978307200000

// rowSourceKey is the ring's group key: which source produced a row.
// Rows without a labelled origin (piped stdin) are ungrouped and never
// quota-limited.
func (c *ClientsStruct) rowSourceKey(row models.Row) string {
	if origin := c.originOf(row.OriginID); origin != nil {
		return origin.Source
	}
	return ""
}

// NewClientsWithBufferShare is NewClientsWithBuffer with an explicit source
// share (the fraction of maxCount one source may hold, 0 < share <= 1) and
// the default per-source load limits.
func NewClientsWithBufferShare(msgs <-chan Message, maxCount int64, maxBytes int64, sourceShare float64) *ClientsStruct {
	return NewClientsWithLimits(msgs, maxCount, maxBytes, sourceShare, DEFAULT_SOURCE_MAX_AGE, DEFAULT_SOURCE_MAX_LINES)
}

// rowArenaFor reserves the row storage: a file-backed mapping where the
// platform allows it (cold pages become droppable, the GC never scans the
// rows), the plain heap otherwise. The mapping is sized with headroom so a
// runtime limit raise (the buffer-size control) stays inside it.
func rowArenaFor(maxCount int64) []models.Row {
	rows := int(maxCount)
	if rows < 1<<19 {
		rows = 1 << 19 // 524k rows: covers the default and the next raise
	}
	if rows > 1<<22 {
		rows = 1 << 22
	}
	items := newRowArena(rows)
	if items != nil {
		utils.Logger.WithFields(logrus.Fields{"rows": rows, "bytes": rows * int(models.SizeofRow)}).
			Info("buffer rows reserved in a mapped arena")
	}
	return items
}

// NewClientsWithLimits is the full knob set: buffer bounds, source share and
// the optional per-source load limits (0 = unlimited).
func NewClientsWithLimits(msgs <-chan Message, maxCount int64, maxBytes int64, sourceShare float64, maxSourceAge time.Duration, maxSourceLines int64) *ClientsStruct {
	if maxSourceAge < 0 {
		maxSourceAge = 0
	}
	if maxSourceLines < 0 {
		maxSourceLines = 0
	}
	if maxCount == 0 {
		maxCount = 1_000_000
	}

	arena := rowArenaFor(maxCount)
	cls := &ClientsStruct{
		mu:          sync.Mutex{},
		mainChan:    msgs,
		clients:     map[string]*Client{},
		ring:        ring.NewBufferWithItems(arena, int(maxCount), maxBytes, weighRow),
		rowArenaCap: cap(arena),
		tsSorted:    true,
		generation:  utils.RandStringRunes(12),
		bodies:      newBodyCache(bodyCacheMaxBytes),
		hubWindow:   time.Duration(BULK_WINDOW_MS) * time.Millisecond,
		stats: Stats{
			MaxCount: maxCount,
			Count:    0,
		},
	}
	// Must happen before Start() consumes the channel.
	cls.ring.SetGroupLimit(cls.rowSourceKey, sourceShare, int(maxSourceLines))
	// a dropped row gives its facet range back to the arena
	cls.ring.SetOnEvict(func(row models.Row) {
		cls.facets.release(row.FacetBase, row.FacetCount)
		if row.InlineLen > 0 {
			delete(cls.inline, row.Seq)
		}
		if row.Ref.Seg < 0 {
			// the last reference on a pinned source file closes its descriptor
			contentstore.DefaultSources.Release(uint32(-int(row.Ref.Seg)))
		}
	})
	cls.maxAgeMs = maxSourceAge.Milliseconds()

	go cls.Start()

	return cls
}

// weighMessage is how the buffer bills one message.
func weighRow(m models.Row) int64 {
	payload := int64(m.Ref.Len) / 8 // a rough share of the ref bookkeeping
	if m.InlineLen > 0 {
		payload = int64(m.InlineLen)
	}
	weight := payload + RECORD_OVERHEAD_BYTES
	if m.OriginID != 0 {
		weight += ORIGIN_OVERHEAD_BYTES
	}
	return weight
}

// SetContentStore attaches the body store; records buffered afterwards keep
// lean rows and resolve their bodies on demand.
func (c *ClientsStruct) SetContentStore(store *contentstore.Store) {
	c.content = store
}

// materialise resolves a lean record's body from the content store. Readers
// ask for it at their boundary (a page, a filter check, an export line)
// instead of the buffer holding every body resident.
func (c *ClientsStruct) materialize(m Message) Message {
	if m.Content == "" && m.HasRef() {
		if m.ContentRef.Seg < 0 {
			pin := uint32(-int(m.ContentRef.Seg))
			key := bodyKey{pin: pin, off: m.ContentRef.Off, len: m.ContentRef.Len}
			if c.bodies != nil {
				if body, ok := c.bodies.get(key); ok {
					m.Content = body
					return m
				}
			}
			body, err := contentstore.DefaultSources.Get(pin, m.ContentRef.Off, m.ContentRef.Len)
			if err == nil {
				m.Content = string(body)
				if c.bodies != nil {
					c.bodies.put(key, m.Content)
				}
			}
			return m
		}
		if c.content != nil {
			if body, err := c.content.Get(m.ContentRef); err == nil {
				m.Content = string(body)
			}
		}
	}
	return m
}

// LiveLimits reports the ring's current budgets (0 = unbounded).
func (c *ClientsStruct) LiveLimits() (int, int64) {
	c.ringMu.RLock()
	defer c.ringMu.RUnlock()
	return c.ring.Limits()
}

// SetBufferLimits changes the buffer's budgets at runtime: what the process
// may hold in memory and in record count. Lowering trims immediately.
func (c *ClientsStruct) SetBufferLimits(maxRecords int64, maxBytes int64) (int, int64) {
	c.ringMu.Lock()
	defer c.ringMu.Unlock()

	items, bytes := c.ring.Limits()
	if maxRecords > 0 {
		items = int(maxRecords)
	}
	if maxBytes > 0 {
		bytes = maxBytes
	}
	// raising the cap past the reservation: rehome the live rows into a
	// larger mapped arena instead of letting append grow off the mapping
	if items > c.rowArenaCap {
		if grown := rowArenaFor(int64(items)); grown != nil {
			c.ring.Rehome(grown)
			c.rowArenaCap = cap(grown)
		}
	}
	c.ring.SetLimits(items, bytes)
	return c.ring.Limits()
}

// Reset empties the buffer completely: records, facet arena, origins,
// inline bodies, epoch bounds and the read caches. Every load starts from
// scratch, so the user sees exactly what they loaded and nothing else.
func (c *ClientsStruct) Reset() {
	c.ringMu.Lock()
	c.ring.Clear()
	c.facets = facetRuns{}
	c.origins = nil
	c.originId = nil
	c.originLabels = nil
	c.inline = nil
	c.epochBounds = nil
	c.tsSorted = true
	c.lastBuffedTs = 0
	c.ringMu.Unlock()

	c.histMu.Lock()
	c.histStates = nil
	c.histOrder = nil
	c.histMu.Unlock()

	c.queryMemoMu.Lock()
	c.queryMemos = nil
	c.queryMemoMu.Unlock()

	c.facetCacheMu.Lock()
	c.facetCache = nil
	c.facetCacheMu.Unlock()

	if c.bodies != nil {
		c.bodies.reset()
	}
	c.dropFacetStates()
	c.facetCountGen.Add(1)

	for _, client := range c.clients {
		client.cursorSeq.Store(0)
	}
}

// PurgeSource drops every buffered record of a source. Detaching a source
// removes its lines from the buffer instead of leaving them behind; records
// of other sources and unlabelled ones are untouched. Returns how many went.
func (c *ClientsStruct) PurgeSource(source string) int {
	c.ringMu.Lock()
	defer c.ringMu.Unlock()

	// a source's rows leave the middle of the buffer: the incremental facet
	// counts are no longer valid for any question
	c.facetCountGen.Add(1)
	return c.ring.RemoveGroup(source)
}

// SetColumnsLoader attaches the layout columns. They are evaluated when a
// message is delivered to a connected client, never when it is buffered, so the
// memory budget is unaffected.
func (c *ClientsStruct) SetColumnsLoader(loader *columns.Loader) {
	c.columnsLoader.Store(loader)
}

// currentSet returns the compiled layout, if one is attached.
func (c *ClientsStruct) currentSet() *columns.Set {
	loader := c.columnsLoader.Load()
	if loader == nil {
		return nil
	}

	// the throttled view: this runs per record on the ingest and facet paths,
	// and a config stat per record was tens of thousands of syscalls per
	// request; a config save through the API invalidates the throttle
	return loader.Cached()
}

// internLabels shares one backing per distinct label value. The labelers
// render strings per record — "pm2" arriving 100k times would otherwise be
// 100k separate allocations — and the labels repeat across nearly every
// record of a source.
var internPool sync.Map

func internLabel(value string) string {
	if value == "" {
		return value
	}
	if canonical, ok := internPool.Load(value); ok {
		return canonical.(string)
	}
	internPool.Store(value, value)
	return value
}

// facetIntern keeps one copy of repeated short facet values. It stops
// growing past facetInternMax so unique values cannot turn it into a leak.
var facetIntern = map[string]string{}

const (
	facetInternMax = 50_000
	facetInternLen = 32
)

func internFacetValue(v string) string {
	if v == "" || len(v) > facetInternLen {
		return v
	}
	if shared, ok := facetIntern[v]; ok {
		return shared
	}
	if len(facetIntern) >= facetInternMax {
		return v
	}
	facetIntern[v] = v
	return v
}

// (the ring's SetOnEvict is wired where the clients are constructed)

// originIntern shares whole origin objects: hundreds of thousands of rows
// carry a handful of distinct origins (a few files x a few levels), and one
// struct per row was the heap profile's second-largest item. Bounded so a
// pathological stream cannot grow it forever.
var originIntern = map[[5]string]*MessageOrigin{}

const originInternMax = 100_000

// shareOrigin interns the strings and then the object itself, returning the
// shared pointer. Origins are immutable once built, so one object can serve
// every row that carries it.
func shareOrigin(origin *MessageOrigin) *MessageOrigin {
	if origin == nil {
		return nil
	}
	origin.Source = internLabel(origin.Source)
	origin.Service = internLabel(origin.Service)
	origin.Unit = internLabel(origin.Unit)
	origin.Level = internLabel(origin.Level)
	origin.Container = internLabel(origin.Container)

	key := [5]string{origin.File, origin.Source, origin.Service, origin.Unit, origin.Level}
	if shared, ok := originIntern[key]; ok {
		return shared
	}
	if len(originIntern) >= originInternMax {
		return origin
	}
	originIntern[key] = origin
	return origin
}

// scanProgress is the live state of a full-buffer scan. Searching outside
// the column data means walking every record (and, later, the content
// store); the walk takes long enough that the user must see it moving.
type scanProgress struct {
	running atomic.Bool
	started atomic.Int64 // unix millis
	total   atomic.Int64
	scanned atomic.Int64
	matched atomic.Int64
}

// ScanStatus is one snapshot of the current (or last) full-buffer scan.
type ScanStatus struct {
	Running   bool    `json:"running"`
	Total     int64   `json:"total"`
	Scanned   int64   `json:"scanned"`
	Matched   int64   `json:"matched"`
	ElapsedMs float64 `json:"elapsed_ms"`
}

// beginScan opens a scan window per operation kind ("records", "facets",
// "histogram") so concurrent heavy reads each report their own progress.
// tickScan advances it; endScan closes it.
func (c *ClientsStruct) beginScan(op string, total int64) {
	p := c.scanFor(op)
	p.total.Store(total)
	p.scanned.Store(0)
	p.matched.Store(0)
	p.started.Store(time.Now().UnixMilli())
	p.running.Store(true)
}

func (c *ClientsStruct) tickScan(op string, matched bool) {
	p := c.scanFor(op)
	p.scanned.Add(1)
	if matched {
		p.matched.Add(1)
	}
}

func (c *ClientsStruct) endScan(op string) {
	c.scanFor(op).running.Store(false)
}

// scanSet is the per-operation progress table, one struct per known scan.
type scanSet struct {
	records   scanProgress
	facets    scanProgress
	histogram scanProgress
}

// scanOps lists the scan kinds in a stable order.
var scanOps = []string{"records", "facets", "histogram"}

// scanFor resolves an operation's progress without a lock or a map lookup:
// tickScan runs per record and the map's mutex was the biggest cost of a
// facet count.
func (c *ClientsStruct) scanFor(op string) *scanProgress {
	switch op {
	case "records":
		return &c.scans.records
	case "facets":
		return &c.scans.facets
	case "histogram":
		return &c.scans.histogram
	}
	return nil
}

// ScanStatus reports how far each kind of heavy read has walked.
func (c *ClientsStruct) ScanStatus() map[string]ScanStatus {
	out := make(map[string]ScanStatus, len(scanOps))
	for _, op := range scanOps {
		p := c.scanFor(op)
		// an operation appears only once it has run (or is running): the
		// old map was created on first use
		if !p.running.Load() && p.started.Load() == 0 && p.scanned.Load() == 0 && p.matched.Load() == 0 {
			continue
		}
		status := ScanStatus{
			Running: p.running.Load(),
			Total:   p.total.Load(),
			Scanned: p.scanned.Load(),
			Matched: p.matched.Load(),
		}
		if started := p.started.Load(); started > 0 {
			status.ElapsedMs = float64(time.Now().UnixMilli() - started)
		}
		out[op] = status
	}
	return out
}

// facetCacheEntry is one memoised recomputation.
type facetCacheEntry struct {
	epoch  uint64
	facets []models.Facet
}

// facetCacheCap bounds the memo; past it the cache restarts rather than
// growing with a buffer that recycles.
const facetCacheCap = 200_000

// cachedRowFacets returns the memoised facets of a row for the given epoch
// without building the message: a stale-epoch count reads them per row and
// the message copy was the bulk of the hit cost.
func (c *ClientsStruct) cachedRowFacets(seq uint64, epoch uint64) ([]models.Facet, bool) {
	c.facetCacheMu.Lock()
	entry, ok := c.facetCache[seq]
	c.facetCacheMu.Unlock()
	if ok && entry.epoch == epoch {
		return entry.facets, true
	}
	return nil, false
}

// facetCacheCeiling returns the memo's entry ceiling: the static cap, raised
// to the size of the scanned window when a scan knows it is larger. A layout
// change makes every row's indexed facets stale, and a ceiling below the row
// count used to make the memo thrash (fill, reset, refill) and recompute the
// whole window on every request.
func (c *ClientsStruct) facetCacheCeiling() int {
	limit := facetCacheCap
	if n := int(c.facetCacheLimit.Load()); n > limit {
		limit = n
	}
	return limit
}

// FacetsFor returns the facet values for one message.
//
// The buffer stores them when a message arrives. A layout reload replaces the
// handlers, so records indexed by an older compilation are recomputed here
// instead of reporting facets that no longer match the layout.
func (c *ClientsStruct) FacetsFor(msg Message) []models.Facet {
	set := c.currentSet()
	if set == nil {
		// no layout attached: whatever the ingest indexed stands
		return msg.Facets
	}

	if msg.FacetEpoch == set.Epoch() {
		return msg.Facets
	}

	epoch := set.Epoch()

	c.facetCacheMu.Lock()
	if entry, ok := c.facetCache[msg.Seq]; ok && entry.epoch == epoch {
		c.facetCacheMu.Unlock()
		return entry.facets
	}
	c.facetCacheMu.Unlock()

	// the body is needed to re-evaluate the facets, not to look them up:
	// materialising before the memo would have cost a pinned-file read per
	// stale row on every facet count
	msg = c.materialize(msg)

	facets, err := set.EvaluateFacets(msg)
	if err != nil {
		return nil
	}

	c.facetCacheMu.Lock()
	if c.facetCache == nil || len(c.facetCache) >= c.facetCacheCeiling() {
		c.facetCache = map[uint64]facetCacheEntry{}
	}
	c.facetCache[msg.Seq] = facetCacheEntry{epoch: epoch, facets: facets}
	c.facetCacheMu.Unlock()

	return facets
}

// ColumnsLoader returns the attached loader, if any.
func (c *ClientsStruct) ColumnsLoader() *columns.Loader {
	return c.columnsLoader.Load()
}

// withColumns renders the layout columns for one message, if a loader is
// attached and it has handlers.
func (c *ClientsStruct) withColumns(msg Message) Message {
	loader := c.columnsLoader.Load()
	if loader == nil {
		return msg
	}
	msg = c.materialize(msg)

	// the throttled view: a layout save refreshes it, so the live columns
	// follow at the same pace the ingest's layout lookups do
	set := loader.Cached()
	if set == nil {
		return msg
	}

	cells, err := set.Evaluate(msg)
	if err != nil {
		utils.Logger.WithField("error", err).Debug("Could not render columns for delivery")
		return msg
	}

	msg.Columns = cells

	return msg
}

// Generation identifies this process run. A cursor that carries a different
// generation came from a previous process and cannot be honoured by seq alone.
func (c *ClientsStruct) Generation() string {
	return c.generation
}

// Window reports the seq range still buffered plus the totals that let a reader
// detect a gap.
func (c *ClientsStruct) Window() WindowInfo {
	c.ringMu.RLock()
	defer c.ringMu.RUnlock()

	return c.windowLocked()
}

// windowLocked is Window for callers that already hold ringMu.
func (c *ClientsStruct) windowLocked() WindowInfo {
	info := WindowInfo{
		Generation: c.generation,
		Count:      c.ring.Len(),
		Bytes:      c.ring.Bytes(),
		Dropped:    c.ring.Dropped(),
	}

	if info.Count > 0 {
		first, _ := c.ring.At(0)
		last, _ := c.ring.At(info.Count - 1)
		info.FirstSeq = first.Seq
		info.LastSeq = last.Seq
	} else {
		info.LastSeq = c.seq.Load()
	}

	return info
}

// deliveryTargets returns the clients that should receive the next message.
func (c *ClientsStruct) deliveryTargets() []*Client {
	if snapshot := c.clientsSnapshot.Load(); snapshot != nil {
		return *snapshot
	}

	return nil
}

// publishClients rebuilds the delivery snapshot. Callers must hold mu.
func (c *ClientsStruct) publishClients() {
	list := make([]*Client, 0, len(c.clients))
	for _, cl := range c.clients {
		list = append(list, cl)
	}
	c.clientsSnapshot.Store(&list)
}

func (c *ClientsStruct) GetClient(clientId string) (*Client, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	cl, ok := c.clients[clientId]
	return cl, ok
}

func (c *ClientsStruct) Load(clientId string, startCount int, count int, includeStart bool) {
	c.PauseFollowing(clientId)

	c.mu.Lock()
	cl, ok := c.clients[clientId]
	c.mu.Unlock()
	if !ok {
		return
	}

	cl.waitForBufferDrain()

	cl.bufferOpMu.Lock()
	defer cl.bufferOpMu.Unlock()

	seen := false
	sent := 0
	c.ringMu.RLock()
	c.ring.Range(func(row models.Row, i int) bool {
		if i+1 == startCount {
			seen = true
			if !includeStart {
				return false
			}
		}

		if !seen {
			return false
		}

		sent++
		cl.handleMessage(c.withColumns(c.rowMessage(row)), true)
		cl.cursorSeq.Store(row.Seq)

		if count > 0 && sent >= count {
			return true
		}
		return false
	})
	c.ringMu.RUnlock()

	cl.flushBuffer()
}

// originID interns an origin object and returns its id (0 = none).
func (c *ClientsStruct) originID(origin *MessageOrigin) uint32 {
	if origin == nil {
		return 0
	}
	if c.originId == nil {
		c.originId = map[*MessageOrigin]uint32{}
	}
	if id, ok := c.originId[origin]; ok {
		return id
	}
	c.origins = append(c.origins, origin)
	id := uint32(len(c.origins))
	c.originId[origin] = id
	// the label cache is filled at the ingest, under the write lock: the read
	// paths only read it
	c.originLabels = append(c.originLabels, originLabelOf(origin))
	return id
}

// originOf resolves an origin id back to its shared object.
// originLabelOfRow resolves a buffered row's origin label from its interned
// origin. Callers hold ringMu; the label table is only read here (the ingest
// fills it under its write lock).
func (c *ClientsStruct) originLabelOfRow(row models.Row) string {
	return c.originLabelByID(row.OriginID)
}

// originLabelByID is originLabelOfRow for an origin id; callers hold ringMu.
func (c *ClientsStruct) originLabelByID(id uint32) string {
	if id == 0 {
		return originLabelOf(nil)
	}
	if idx := int(id) - 1; idx >= 0 && idx < len(c.originLabels) {
		if label := c.originLabels[idx]; label != "" {
			return label
		}
	}
	return originLabelOf(c.originOf(id))
}

// originOf resolves an origin id back to its shared object.
func (c *ClientsStruct) originOf(id uint32) *MessageOrigin {
	if id == 0 || int(id) > len(c.origins) {
		return nil
	}
	return c.origins[id-1]
}

// epochBound marks where a new layout generation starts in seq order.
type epochBound struct {
	seq   uint64
	epoch uint64
}

// facetEpochOf resolves the layout generation of a row from the boundary
// list (the ring keeps one current generation; reloads append a boundary).
func (c *ClientsStruct) facetEpochOf(seq uint64) uint64 {
	epoch := uint64(0)
	for _, bound := range c.epochBounds {
		if seq < bound.seq {
			break
		}
		epoch = bound.epoch
	}
	return epoch
}

// eachRowChunk copies the buffer range in bounded chunks under short locks:
// a full-window copy held the ring for the whole scan, while a chunk is
// collected between ticks. A full-buffer walk copies the whole buffer out of
// the ring (22 MB at 357k rows), so the buffers are kept by the clients and
// reused between walks: a walk allocates one only when every kept buffer is
// busy.
func (c *ClientsStruct) eachRowChunk(from, to int, fn func(rows []models.Row) bool) {
	const chunk = rowChunkSize
	if from >= to {
		return
	}
	buf := c.rowChunk()
	defer c.putRowChunk(buf)

	for start := from; start < to; start += chunk {
		end := start + chunk
		if end > to {
			end = to
		}
		n := end - start
		c.ringMu.RLock()
		for i := 0; i < n; i++ {
			row, ok := c.ring.At(start + i)
			if !ok {
				n = i
				break
			}
			buf[i] = row
		}
		c.ringMu.RUnlock()
		if !fn(buf[:n]) {
			return
		}
	}
}

// The scan chunk buffers. They outlive a walk (a chart question and a facet
// count walk the same buffer), so they belong to the clients rather than to a
// sync.Pool: a pool is emptied by every GC, and the next walk then allocated a
// fresh 229 KB chunk — an allocation that landed inside the read paths'
// steady state and made the benchmark's B/op flap between runs.
const rowChunkSize = 4096

// rowChunkBuffers is how many chunk buffers one clients keeps for concurrent
// walks; a walk that finds none free allocates its own.
const rowChunkBuffers = 4

func (c *ClientsStruct) rowChunk() []models.Row {
	c.chunkMu.Lock()
	n := len(c.chunkBufs)
	if n > 0 {
		buf := c.chunkBufs[n-1]
		c.chunkBufs = c.chunkBufs[:n-1]
		c.chunkMu.Unlock()
		return buf
	}
	c.chunkMu.Unlock()

	return make([]models.Row, rowChunkSize)
}

func (c *ClientsStruct) putRowChunk(buf []models.Row) {
	if cap(buf) < rowChunkSize {
		return
	}
	buf = buf[:rowChunkSize]
	c.chunkMu.Lock()
	if len(c.chunkBufs) < rowChunkBuffers {
		c.chunkBufs = append(c.chunkBufs, buf)
	}
	c.chunkMu.Unlock()
}

// rowMessage materialises the wire form of one row, copying its facet range
// out of the arena so a later reuse of the slot cannot rewrite it.
func (c *ClientsStruct) rowMessage(row models.Row) Message {
	msg := row.Message()
	msg.Facets = c.facets.slice(row.FacetBase, row.FacetCount)
	msg.FacetEpoch = c.facetEpochOf(row.Seq)
	msg.Origin = c.originOf(row.OriginID)
	if row.InlineLen > 0 {
		if inline := c.inline[row.Seq]; inline != nil {
			msg.MessageType = inline.MessageType
			if inline.IdOverride != "" {
				msg.Id = inline.IdOverride
			} else {
				msg.MessageType = "log"
			}
			msg.Content = inline.Content
			msg.JsonContent = inline.JsonContent
			msg.Columns = inline.Columns
		}
	}
	return msg
}

// rowsToMessages materialises the wire form of buffered rows at a read
// boundary. Bodies are not fetched here: callers pull them from the content
// store exactly where they need them (materialize and friends).
func (c *ClientsStruct) rowsToMessages(rows []models.Row) []Message {
	out := make([]Message, len(rows))
	for i := range rows {
		out[i] = c.rowMessage(rows[i])
	}
	return out
}

func (c *ClientsStruct) PeekLog(idxs []int) []Message {
	msgs := []Message{}

	c.ringMu.RLock()
	defer c.ringMu.RUnlock()

	for _, idx := range idxs {
		row, ok := c.ring.At(idx)
		if !ok {
			continue
		}
		msgs = append(msgs, c.rowMessage(row))
	}

	return msgs
}

// Snapshot copies the messages in [from, to). A negative to means "to the end".
// The copy happens under the ring lock and is released before the caller
// serialises it, so a slow exporter never blocks ingest for longer than the copy.
func (c *ClientsStruct) Snapshot(from, to int) []Message {
	c.ringMu.RLock()
	defer c.ringMu.RUnlock()

	return c.rowsToMessages(c.ring.Slice(from, to))
}

// SnapshotTail copies at most the newest n messages (n <= 0 means "all"). It is
// the bounded read an export or an API page needs: the cost is proportional to
// what is returned, not to what is buffered.
func (c *ClientsStruct) SnapshotTail(n int) []Message {
	c.ringMu.RLock()
	defer c.ringMu.RUnlock()

	size := c.ring.Len()
	from := 0
	if n > 0 && size > n {
		from = size - n
	}

	msgs := c.rowsToMessages(c.ring.Slice(from, size))
	// A snapshot is for reading: bodies come back with their rows.
	for i := range msgs {
		msgs[i] = c.materialize(msgs[i])
	}
	return msgs
}

// Messages returns a snapshot of the messages currently held in the buffer,
// oldest first.
//
// Deprecated: use Snapshot or SnapshotTail, which can express a window.
func (c *ClientsStruct) Messages() []Message {
	return c.Snapshot(0, -1)
}

func (c *ClientsStruct) Stats() Stats {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()

	return c.stats
}

func (c *ClientsStruct) ClientStats(clientId string) ClientStats {
	stats := ClientStats{}
	cl, exists := c.GetClient(clientId)
	if !exists {
		return stats
	}

	cursor := cl.cursorSeq.Load()

	c.ringMu.RLock()
	size := c.ring.Len()
	var lastSeq uint64
	if size > 0 {
		last, _ := c.ring.At(size - 1)
		lastSeq = last.Seq
	}
	c.ringMu.RUnlock()

	behind := 0
	if lastSeq > cursor {
		behind = int(lastSeq - cursor)
	}

	// CountToTail and LastDeliveredIdIdx keep the semantics the UI has always
	// used: the count includes the message the cursor is on, and the index is
	// its position in the retained window. A cursor that has fallen out of the
	// window (its messages were evicted) is reported as "everything is behind
	// you", which is the honest answer.
	toTail := 0
	idx := 0
	if size > 0 {
		toTail = size
		if behind+1 < size {
			toTail = behind + 1
		}
		idx = size - toTail
	}

	stats.LastDeliveredId = strconv.FormatUint(cursor, 10)
	stats.LastDeliveredSeq = cursor
	stats.LastDeliveredIdIdx = idx
	stats.CountToTail = toTail

	return stats
}

func (c *ClientsStruct) ResumeFollowing(clientId string, sinceCursor bool) {
	cl, ok := c.GetClient(clientId)
	if !ok {
		return
	}

	cl.bufferOpMu.Lock()
	defer cl.bufferOpMu.Unlock()

	if sinceCursor {
		cursor := cl.cursorSeq.Load()

		c.ringMu.RLock()
		c.ring.Range(func(row models.Row, _ int) bool {
			if row.Seq <= cursor {
				return false
			}

			cl.handleMessage(c.withColumns(c.rowMessage(row)), true)
			cl.cursorSeq.Store(row.Seq)
			return false
		})
		c.ringMu.RUnlock()
	}

	cl.flushBuffer()
	cl.setCursor(CURSOR_FOLLOWING)
}

func (c *ClientsStruct) PauseFollowing(clientId string) {
	cl, ok := c.GetClient(clientId)
	if !ok {
		return
	}

	cl.bufferOpMu.Lock()
	cl.setCursor(CURSOR_STOPPED)
	cl.bufferOpMu.Unlock()

	cl.waitForBufferDrain()
}

// starts a delivery channel to all clients
func (c *ClientsStruct) Start() {
	if c.started {
		utils.Logger.Debug("Clients delivery loop already started")
		return
	}

	c.started = true
	go c.hubFlushLoop(c.hubWindow)
	for {
		msg := <-c.mainChan

		// Source-labelled records carry the load policy: a misparsed relative
		// timestamp (kernel uptime seconds land in 1970) is restamped with
		// the arrival time — one such record drags the chart across decades —
		// and records older than the age limit never load at all.
		if msg.Origin != nil && msg.Origin.Source != "" {
			if msg.Ts < minSaneTsMs {
				msg.Ts = time.Now().UnixMilli()
			}
			if c.maxAgeMs > 0 && time.Now().UnixMilli()-msg.Ts > c.maxAgeMs {
				continue
			}
		}

		// One layout lookup for the three decisions below (the middleware,
		// the per-line parser, the facet index). The throttled view: checking
		// the config file per record was a stat per record, and the layout's
		// save path invalidates the throttle.
		var set *columns.Set
		if loader := c.columnsLoader.Load(); loader != nil {
			set = loader.Cached()
		}

		// Middlewares transform the message itself, so they run before it is
		// buffered: every reader must see the transformed record.
		if set != nil && set.HasMiddlewares() {
			transformed, keep, err := set.Apply(msg)
			switch {
			case err != nil:
				utils.Logger.WithField("error", err).Warn("Middleware failed, keeping the original message")
			case !keep:
				continue
			default:
				msg = transformed
			}
		}

		// The sequence number is assigned here, the single writer, so it is
		// monotonic no matter how producers are scheduled. Dropped messages do
		// not consume a number, which keeps the retained seq range contiguous.
		msg.Seq = c.seq.Add(1)

		// A layout-level per-line parser turns a plain-text line into the
		// fields the columns and facets read — before anything reads the
		// payload.
		if msg.Content != "" && !msg.IsJson {
			if set != nil && set.HasParser() {
				if payload, tsMillis := set.ParseLine(msg.Content); payload != nil {
					msg.JsonContent = payload
					msg.IsJson = true
					if tsMillis > 0 {
						msg.Ts = tsMillis
					}
				}
			}
		}

		// Facets are indexed once, on the way in. A query then counts them over
		// the whole buffer without running any JavaScript, which is what makes
		// facet counts reflect every record rather than the rows a client
		// happens to have loaded.
		if set.HasFaceted() {
			facets, err := set.EvaluateFacets(msg)
			if err != nil {
				utils.Logger.WithField("error", err).Debug("Could not index facets for a message")
			} else {
				msg.Facets = facets
				msg.FacetEpoch = set.Epoch()
			}
		}

		// Facet values repeat massively (levels, statuses, routes) while some
		// are unique per record; interning the short ones keeps the repeated
		// strings single-copy and bounds the table by entry count.
		if msg.Facets != nil {
			for i := range msg.Facets {
				msg.Facets[i].Value = internFacetValue(msg.Facets[i].Value)
			}
		}

		// Lean storage on the way in: one copy of a JSON line (the payload is
		// derived from the content when needed), shared label strings, and —
		// with a content store — the body itself on disk. The buffer keeps a
		// lean row; readers materialise the body at their boundary.
		// The live delivery of this very record still has the body here: it is
		// kept aside so a row consumer does not re-read the pinned file for a
		// line the ingest just had in hand.
		liveContent := msg.Content
		msg.Dedup()
		msg.Origin = shareOrigin(msg.Origin)
		if c.content != nil {
			if msg.ContentRef.Seg < 0 {
				// the sources pipeline referenced the source file: the bytes
				// are read in place, no copy in the store
				msg.Content = ""
			} else if ref, err := c.content.PutString(msg.Content); err == nil {
				msg.ContentRef = ref
				msg.Content = ""
			}
		}

		c.ringMu.Lock()
		row := msg.Row()
		if msg.Origin != nil {
			row.OriginID = c.originID(msg.Origin)
		}
		if len(msg.Facets) > 0 {
			base, count := c.facets.put(msg.Facets)
			row.FacetBase, row.FacetCount = base, count
		}
		// a body kept in memory (no content store) or an id that is not a
		// microsecond timestamp rides the side table
		numericID := msg.IdMicros != 0
		if msg.Id != "" {
			_, idErr := strconv.ParseInt(msg.Id, 10, 64)
			numericID = idErr == nil
		}
		if !numericID || row.InlineLen > 0 ||
			msg.Columns != nil || (msg.MessageType != "" && msg.MessageType != "log") {
			if c.inline == nil {
				c.inline = map[uint64]*models.InlineBody{}
			}
			idOverride := ""
			if !numericID {
				idOverride = msg.Id
			}
			c.inline[msg.Seq] = &models.InlineBody{
				MessageType: msg.MessageType,
				IdOverride:  idOverride,
				Content:     msg.Content,
				JsonContent: msg.JsonContent,
				Columns:     msg.Columns,
			}
			if row.InlineLen == 0 && idOverride != "" {
				row.InlineLen = 1 // the id alone still needs the table
			}
		}
		if n := len(c.epochBounds); n == 0 || c.epochBounds[n-1].epoch != msg.FacetEpoch {
			c.epochBounds = append(c.epochBounds, epochBound{seq: msg.Seq, epoch: msg.FacetEpoch})
		}
		if msg.Ts < c.lastBuffedTs {
			c.tsSorted = false
		}
		c.lastBuffedTs = msg.Ts
		c.ring.Push(row)
		buffered := c.ring.Len()
		bufferedBytes := c.ring.Bytes()
		dropped := c.ring.Dropped()
		c.ringMu.Unlock()

		c.statsMu.Lock()
		if c.stats.FirstMessageAt.IsZero() {
			c.stats.FirstMessageAt = time.Now()
		}
		c.stats.Count = buffered
		c.stats.TotalCount++
		c.stats.DroppedCount = dropped
		c.stats.BufferBytes = bufferedBytes
		c.stats.LastMessageAt = time.Now()
		c.statsMu.Unlock()

		targets := c.deliveryTargets()
		// Only a row consumer needs the assembled message: the signal clients
		// (the Web UI) re-read over HTTP, so the ingest skips the pinned-body
		// materialize, the column rendering and the id formatting for them.
		rows := false
		for _, cl := range targets {
			// a stopped follower discards the records anyway: only a following
			// row consumer needs the message assembled
			if !cl.signal && cl.following.Load() {
				rows = true
				break
			}
		}
		if rows {
			// the body the ingest had (it was blanked for the lean row): no
			// pinned-file read and no string copy for the live delivery
			if msg.Content == "" && liveContent != "" {
				msg.Content = liveContent
			}
			// the live wire carries the id as a string: the ingest no longer
			// formats it, the buffer keeps the int64
			if msg.Id == "" && msg.IdMicros != 0 {
				msg.Id = strconv.FormatInt(msg.IdMicros, 10)
			}
			// the ingest trusts its sources and does not prove a payload
			// valid; the wire does (a malformed json_content would fail the
			// whole batch's marshal, not just its own record)
			if msg.IsJson && len(msg.JsonContent) > 0 && !json.Valid(msg.JsonContent) {
				msg.JsonContent = nil
			}
			// Rendering happens only when somebody is listening: an instance used
			// purely through the API pays nothing for the UI's layout.
			msg = c.withColumns(msg)
		}

		if rows {
			// the row followers share one buffer and one marshal per batch
			c.hubMu.Lock()
			c.hubBuf = append(c.hubBuf, msg)
			c.hubMu.Unlock()
		}

		for _, cl := range targets {
			if cl.signal {
				cl.noteSignal(msg)
			}
		}
	}
}

func (c *ClientsStruct) Join(tailLen int, shouldFollow bool) *Client {
	return c.JoinWith(tailLen, shouldFollow, false)
}

// JoinWith connects a client. A signal client (the Web UI) follows but stores
// no rows: the flush sends one NewDataMessage per window and the rows are
// read over HTTP. tailLen is ignored for it (the UI loads its own page).
func (c *ClientsStruct) JoinWith(tailLen int, shouldFollow, signal bool) *Client {
	cl := NewClient()
	if signal {
		cl.signal = true
		cl.signalCh = make(chan models.NewDataMessage, 1)
		shouldFollow = true
		tailLen = 0
	}
	// the flush loop reads the client's shape (signal vs rows), so it starts
	// once the shape is settled
	go cl.startBufferFlushLoop()

	c.mu.Lock()
	c.clients[cl.id] = cl
	c.currentlyConnected++
	c.publishClients()
	c.mu.Unlock()

	// deliver last N messages from a buffer upon connection
	c.ringMu.RLock()
	size := c.ring.Len()
	// A zero tail means "deliver nothing on join", which is what a client that is
	// about to load its own window expects.
	from := size
	if tailLen > 0 {
		from = size - tailLen
		if from < 0 {
			from = 0
		}
	}
	tail := c.rowsToMessages(c.ring.Slice(from, size))
	c.ringMu.RUnlock()

	cl.bufferOpMu.Lock()
	for _, msg := range tail {
		cl.handleMessage(c.withColumns(msg), true)
	}
	if shouldFollow {
		cl.setCursor(CURSOR_FOLLOWING)
	}
	cl.bufferOpMu.Unlock()

	return cl
}

func (c *ClientsStruct) Close(id string) {
	c.mu.Lock()
	cl, ok := c.clients[id]
	if !ok {
		c.mu.Unlock()
		return
	}

	delete(c.clients, id)
	c.currentlyConnected--
	c.publishClients()
	c.mu.Unlock()

	cl.close()
}

func InitChannel() {
	if Ch != nil {
		return
	}

	Ch = make(chan models.Message, 1000)
}

func InitializeClients(config Config) *ClientsStruct {
	if Clients != nil {
		return Clients
	}

	bts := int64(0)

	if config.AppendToFileRotateMaxSize != "" {
		var err error
		bts, err = utils.ParseRotateSize(config.AppendToFileRotateMaxSize)

		if err != nil {
			panic(fmt.Errorf("file rotate size parse error: %w", err))
		}
	}

	mainChan := utils.ProcessIncomingMessagesWithRotation(Ch, config.AppendToFile, config.AppendToFileRaw, bts, 1000)

	maxBytes := config.BufferBytes
	if maxBytes == 0 {
		maxBytes = DEFAULT_BUFFER_BYTES
	}

	sourceShare := config.MaxSourceShare
	if sourceShare == 0 {
		sourceShare = DEFAULT_SOURCE_SHARE
	}
	Clients = NewClientsWithLimits(mainChan, config.MaxMessageCount, maxBytes, sourceShare,
		config.MaxSourceAge, config.MaxSourceLines)
	// the reaper: on by default; a source backfill is activity, not idle time
	var loading func() bool
	if config.Sources != nil {
		loading = func() bool { return config.Sources.LoadProgress().Loading }
	}
	Clients.SetReaper(config.Reaper, config.ReaperIdle, loading)

	loader := columns.NewLoader(config.ConfigFilePath)
	loader.SetFallback(config.DefaultLayout)
	Clients.SetColumnsLoader(loader)

	// Bodies live on disk so the buffer keeps lean rows; the store sits next
	// to the config file unless told otherwise.
	contentDir := config.ContentDir
	if contentDir == "" {
		contentDir = "logdy-content"
	}
	if store, err := contentstore.Open(contentDir, contentstore.DefaultSegmentSize, contentstore.DefaultBudget); err == nil {
		Clients.SetContentStore(store)
	} else {
		utils.Logger.WithField("error", err).Warn("content store unavailable, bodies stay in the buffer")
	}

	return Clients
}
