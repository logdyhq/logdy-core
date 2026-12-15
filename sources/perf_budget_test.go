package sources

import "testing"

// The per-line JSON ingest is the hottest loop: a regression that allocates
// per record is visible here before it reaches a benchmark run.
func TestPerfJSONLineIngestIsAllocationFree(t *testing.T) {
	d, err := ParseDescriptor([]byte(pm2JSONDescriptor))
	if err != nil {
		t.Fatal(err)
	}
	jf := newJSONFast(d)
	path := "/var/log/trader-out.log"

	allocs := testing.AllocsPerRun(5, func() {
		jf.scan(benchJSONLine)
		ts, _ := jf.timestamp()
		file := jf.fileFieldsFor(path)
		labs := jf.labels(file)
		_ = jf.origin(path, file, labs)
		sinkTime = ts
		sinkLabels = labs
	})
	if allocs != 0 {
		t.Fatalf("the JSON line ingest allocated %.0f objects, want 0", allocs)
	}
}
