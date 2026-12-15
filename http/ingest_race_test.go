package http

import (
	"fmt"
	"net/url"
	"sync"
	"testing"

	. "github.com/logdyhq/logdy-core/models"
)

// The facet selection and the chart's groups read the facet arena while the
// ingest appends rows. The reads take the ring lock around their arena reads;
// under -race this covers the histogram, the facet counts and the records
// selection paths against a live producer.
func TestSelectionReadsDuringConcurrentIngest(t *testing.T) {
	f := facetFixture(t, 100)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 100; i < 1100; i++ {
			level := "info"
			if i%2 == 0 {
				level = "error"
			}
			line := fmt.Sprintf(`{"level":%q,"service":"api","n":%d}`, level, i)
			f.ch <- Message{
				Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true,
				Mtype: MessageTypeStdout, Ts: 1700000000000 + int64(i),
			}
		}
	}()

	for i := 0; i < 30; i++ {
		f.histogram(t, "buckets=8&group=Level&facet=Level:error")
		f.histogram(t, "buckets=8")
		f.facetsOf(t, url.Values{"facet": {"Level:error"}})
		f.facetsOf(t, url.Values{})
		f.records(t, "limit=50&facet=Level:error")
	}
	wg.Wait()
}
