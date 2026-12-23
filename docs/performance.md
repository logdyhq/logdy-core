# Performance

Numbers recorded on the reference box (a 3-vCPU Scaleway instance, 357k
buffered trader lines, `--gogc 50`) and locally (Apple silicon, Go 1.26),
with the commits that produced them. The gates around them:

- allocation budgets run in `go test` (`TestPerf…`), so a change that adds an
  allocation to a hot path fails the ordinary test run;
- `./scripts/bench.sh` compares the committed benchmarks with
  `bench/baseline.txt` and fails on a regression (allocations and bytes
  everywhere, timings on the baseline's machine and Go version);
- the numbers below are the scenarios those paths cover.

## The UI's live socket is a signal

`ws?signal=1` sends one `new_data` frame per flush window; the rows come from
the HTTP reads. A row consumer (`should_follow=true`) still gets the rows.

- a stalled row follower no longer holds the ingest: 50k records ingest while
  its socket never drains; its queue stays at 8 batches and the drop is
  counted (`http/signal_client_test.go`);
- the six trader files load in 1.35–1.67 s each (26.9 s total for 6 files
  before the delivery work; the CPU is the ingest itself now).

## Reads

| request (357k buffered records) | first read | repeat / incremental |
|---|---:|---:|
| facet sidebar (full buffer) | 51–72 ms | 0.7–2.6 ms |
| histogram (whole buffer) | 102–136 ms | 10–15 ms |
| histogram, grouped by a facet | 110 ms (the question's first read) | 10–27 ms |
| histogram, a facet click (new selection) | **52 ms** (a view of the matches) | 28 ms |
| records page (500, facet-filtered, scan=all) | **~44 ms → see note** | 16–21 ms |
| expression query over the 20k tail | 370 ms | 77 ms |

The facet-filtered page read used to walk and copy the whole window when the
UI sent `scan=all` (a rare value must not be hidden by the scan budget): 358k
rows, ~1.78s on the box for a selection that matches 99.9% of the buffer. The
tail read now walks backwards from the newest row and stops once the page
(500) is full, unless it is counting facets (`facets=1`) or evaluating a
query — those still need the whole window. The scan progress wrapper is only
applied to query filters, so a facet-only read stays on the index path. The
50k-row benchmark read is ~79µs (1002 allocs, the 500-row page); the box's
`scan=all&facet=level:debug` page returns in ~0.3 ms (measured after the fix).

The sidebar and the chart keep one state per question (query, group, window,
scan budget, layout epoch) and count only the rows after their seq watermark.
A facet selection is a *view* of that question's matches — the indexes of the
matches that carry it, their time range and how far the view has absorbed the
state's matches (4 bytes per matched entry) — so clicking a facet filters the
remembered matches instead of re-walking the buffer. The click went from
320 ms (the selection was part of the question) to 52 ms on the box's 357k
records; repeated ticks with a selection are 28 ms.

The question still recomputes from the whole buffer when the query, the group
or the window changes. The cache holds up to 4 questions, up to 8 selection
views each, and is capped at 64 MB of match entries: one full-buffer question
always fits, the second (the ungrouped/grouped pair) where the cap allows.
Before the cap, the 2x-buffer allowance at the 1M-record limit was 2M entries
(~110 MB); the box's RSS after several selection questions is now ~150 MB
(was 170–230 MB), including the scan chunk buffers that removed the per-walk
22 MB of chunk copies.

## Allocation figures (committed benchmarks, 50k retained rows)

| benchmark | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| facet counts, full (`BenchmarkFacetCounts/full`) | 2.21 ms | 2.8 MB | 33 |
| facet counts, incremental | 4.1 µs | 1.8 KB | 14 |
| histogram, new grouped question | 1.74 ms | 1.6 MB | 14 |
| histogram, incremental grouped | 0.88–1.09 ms | 47 KB | 12 |
| histogram, facet selection view (repeat) | 0.78 ms | 1 KB | 10 |
| `Evaluate` declarative, per record | 535–632 ns | 1.2 KB | 7 |
| `Evaluate` decoded (the old path) | 1518–1699 ns | 2.2 KB | 30 |
| materialize, cached pinned body | 23–25 ns | 0 | 0 |
| materialize, pread | 606–668 ns | 688 B | 6 |
| JSON line ingest | 299–318 ns | 0 | 0 |
| full declarative load (20k lines) | ~16 ms | — | ~31k |
| hub fanout, 400-record batch to 4 followers | 123–133 µs | 149 KB | 405 |

The histogram's new-question bytes are the state's match array; the
allocation-count regression (40,058 per-row group slices for one question) was
fixed by storing the single group value inline. The match entry is 48 bytes
(the facet range and origin id it carries for the selection views, pinned by
`TestPerfStructSizes`), the scan chunk buffers are kept by the process (the
incremental read was 2.8 MB/op, now 47 KB) and an unfiltered question's matches
are allocated at the examined size instead of grown into.

## Reproduce

```bash
go test ./columns ./http ./sources -run '^$' -bench . -benchmem
./scripts/bench.sh            # compare with bench/baseline.txt (fails on regression)
make bench-baseline           # record a new baseline after an intended change
```

`bench/baseline.txt` records the GOOS/GOARCH/Go version it was written with:
timings are only gated there, allocations and bytes are compared on any
machine. `make check` and the CI's `bench` job run the `--allocs` comparison.
The allocation count is compared with a 0.1 % allowance: a load through a
channel allocates a few batches whose count follows the scheduler (~15
allocations on the 20k-line load benchmark), which must not fail the gate, while
a per-record allocation a hot path adds is thousands.
