package columns

import (
	"github.com/dop251/goja"
)

// buildRuntime compiles a raw JS function for tests that need to drive parseCell
// with values the TypeScript wrapper would not normally produce.
func buildRuntime(t interface {
	Helper()
	Fatalf(string, ...any)
}, js string) (*goja.Runtime, goja.Callable) {
	t.Helper()

	rt := goja.New()

	value, err := rt.RunString("(" + js + ")")
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	fn, ok := goja.AssertFunction(value)
	if !ok {
		t.Fatalf("not a function")
	}

	return rt, fn
}

func gojaUndefined(rt *goja.Runtime) goja.Value {
	return goja.Undefined()
}
