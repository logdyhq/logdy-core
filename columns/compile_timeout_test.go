package columns

import (
	"strings"
	"testing"
	"time"
)

// A layout's top-level code is evaluated while the loader holds its mutex: a
// layout with a top-level loop must not hang the process, it must fail to
// compile.
func TestCompileStopsATopLevelLoop(t *testing.T) {
	start := time.Now()
	_, err := Compile([]byte(`{"name":"hang","parser":{"tsCode":"(function(){while(true){}})()"},"columns":[]}`))
	if err == nil {
		t.Fatal("a looping parser layout must not compile")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("unexpected error: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("compile took %v; the interrupt did not fire", time.Since(start))
	}
}
