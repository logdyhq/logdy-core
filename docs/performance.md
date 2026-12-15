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
| histogram, grouped by a facet | 320 ms → 174 ms → **see #1 work** | 10–27 ms |
| records page (500, facet-filtered) | 21 ms | 21 ms |
| expression query over the 20k tail | 370 ms | 77 ms |

The sidebar and the chart keep one state per question (query, selection,
window) and count only the rows after their seq watermark. Anything that
changes the question — a new facet selection, a group change, a zoom —
recomputes from the whole buffer. Making the facet selection stop changing
the histogram's question is tracked as the next step (a selection currently
costs a full walk, which is the 300 ms the sidebar click used to show).

## Allocation figures (committed benchmarks, 50k retained rows)

| benchmark | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| facet counts, full (`BenchmarkFacetCounts/full`) | 2.21 ms | 2.8 MB | 33 |
| facet counts, incremental | 4.1 µs | 1.8 KB | 14 |
| histogram, new grouped question | 2.83 ms | 13.8 MB | 58 |
| histogram, incremental grouped | 0.79–0.92 ms | 2.8 MB | 26 |
| `Evaluate` declarative, per record | 535–632 ns | 1.2 KB | 7 |
| `Evaluate` decoded (the old path) | 1518–1699 ns | 2.2 KB | 30 |
| materialize, cached pinned body | 23–25 ns | 0 | 0 |
| materialize, pread | 606–668 ns | 688 B | 6 |
| JSON line ingest | 299–318 ns | 0 | 0 |
| full declarative load (20k lines) | ~16 ms | — | ~31k |
| hub fanout, 400-record batch to 4 followers | 123–133 µs | 149 KB | 405 |

The histogram's new-question bytes are the state's match array; the
allocation-count regression (40,058 per-row group slices for one question) was
fixed by storing the single group value inline (40-byte `histMatch`, pinned by
`TestPerfStructSizes`).

## Reproduce

```bash
go test ./columns ./http ./sources -run '^$' -bench . -benchmem
./scripts/bench.sh            # compare with bench/baseline.txt (fails on regression)
make bench-baseline           # record a new baseline after an intended change
```

`bench/baseline.txt` records the GOOS/GOARCH/Go version it was written with:
timings are only gated there, allocations and bytes are compared on any
machine. `make check` and the CI's `bench` job run the `--allocs` comparison.
