package columns

import (
	"testing"

	"github.com/logdyhq/logdy-core/models"
)

// The read-side column rendering (what the records page and a row consumer
// call per record): the byte pass against the decoded path.
func benchmarkEvaluate(b *testing.B, layout string, fast bool) {
	set, err := Compile([]byte(layout))
	if err != nil {
		b.Fatal(err)
	}
	if !fast {
		set.evalFastOK = false
	}
	line := `{"ts":"2026-12-14T10:04:30.123Z","diff_ms":30012,"level":"debug","msg":"Binance request","data":{"n":1,"price":1.25}}`
	msg := models.Message{Content: line, JsonContent: []byte(line), IsJson: true, Ts: 1765725870123}

	b.ReportAllocs()
	b.SetBytes(int64(len(line)))
	for i := 0; i < b.N; i++ {
		cells, err := set.Evaluate(msg)
		if err != nil || len(cells) == 0 {
			b.Fatal(err)
		}
	}
}

func BenchmarkEvaluateTraderFast(b *testing.B)    { benchmarkEvaluate(b, layoutTrader, true) }
func BenchmarkEvaluateTraderDecoded(b *testing.B) { benchmarkEvaluate(b, layoutTrader, false) }

func BenchmarkEvaluateManyPage(b *testing.B) {
	set, err := Compile([]byte(layoutTrader))
	if err != nil {
		b.Fatal(err)
	}
	line := `{"ts":"2026-12-14T10:04:30.123Z","diff_ms":30012,"level":"debug","msg":"Binance request"}`
	msg := models.Message{Content: line, JsonContent: []byte(line), IsJson: true, Ts: 1765725870123}
	msgs := make([]models.Message, 500)
	for i := range msgs {
		msgs[i] = msg
	}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		cells, err := set.EvaluateMany(msgs)
		if err != nil || len(cells) != len(msgs) {
			b.Fatal(err)
		}
	}
}
