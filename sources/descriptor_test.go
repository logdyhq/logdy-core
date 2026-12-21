package sources

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every schema violation must fail at load time with an actionable message:
// a descriptor that only breaks when a line arrives is a 3am surprise.
func TestDescriptorValidationFailures(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			"missing source", "detect: [{file: /x}]\nread: {type: tail, paths: [/x]}",
			"source",
		},
		{
			"missing detect", "source: x\nread: {type: tail, paths: [/x]}",
			"detect",
		},
		{
			"probe sets two kinds", "source: x\ndetect: [{file: /x, cmd: y}]\nread: {type: tail, paths: [/x]}",
			"exactly one",
		},
		{
			"resolve step sets two inputs", "source: x\ndetect: [{file: /x}]\nread: {type: tail}\nresolve: [{run: 'true', config: /x}]",
			"at most one of",
		},
		{
			"resolve step does nothing", "source: x\ndetect: [{file: /x}]\nread: {type: tail}\nresolve: [{}]",
			"does nothing",
		},
		{
			"resolve parse with files", "source: x\ndetect: [{file: /x}]\nread: {type: tail}\nresolve: [{files: '/tmp/*.log', parse: 'a <path>'}]",
			"parse needs",
		},
		{
			"resolve bad parse template", "source: x\ndetect: [{file: /x}]\nread: {type: tail}\nresolve: [{run: 'echo x', parse: 'broken <path'}]",
			"unbalanced <",
		},
		{
			"resolve unbalanced optional", "source: x\ndetect: [{file: /x}]\nread: {type: tail}\nresolve: [{run: 'echo x', parse: 'a [<path>'}]",
			"unbalanced [",
		},
		{
			"resolve optional unbalanced placeholder", "source: x\ndetect: [{file: /x}]\nread: {type: tail}\nresolve: [{run: 'echo x', parse: 'a [<path]'}]",
			"unbalanced <",
		},
		{
			"unknown read type", "source: x\ndetect: [{file: /x}]\nread: {type: nope}",
			"read.type",
		},
		{
			"stream without stream", "source: x\ndetect: [{file: /x}]\nread: {type: stream}",
			"stream needs",
		},
		{
			"push without push", "source: x\nread: {type: push}",
			"push needs",
		},
		{
			"unknown parse type", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nparse: {type: nope}",
			"unknown parse.type",
		},
		{
			"log_format without format", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nparse: {type: log_format}",
			"log_format needs parse.format",
		},
		{
			"log_format invalid", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nparse: {type: log_format, format: '${oops'}",
			"unterminated",
		},
		{
			"bad regex", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nparse: {type: regex, pattern: '('}",
			"bad parse.pattern",
		},
		{
			"bad file_pattern", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nparse: {type: plain, file_pattern: '('}",
			"bad parse.file_pattern",
		},
		{
			"bad ts_base", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nparse: {type: plain, ts_base: epoch}",
			"ts_base",
		},
		{
			"level from without rules", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nmap: {level: {from: level}}",
			"needs rules",
		},
		{
			"level mapping without from", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nmap: {level: {\"5xx\": error}}",
			"from",
		},
		{
			"level is a list", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nmap: {level: [a, b]}",
			"level must be a template string or a mapping",
		},
		{
			"level mapping has a nested value", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nmap:\n  level:\n    from: level\n    oops:\n      nested: true\n",
			"parsing descriptor",
		},
		{
			"level modulo is not a positive integer", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nmap: {level: {from: p, modulo: zero}}",
			"positive integer",
		},
		{
			"level modulo is zero", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nmap: {level: {from: p, modulo: 0}}",
			"positive integer",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseDescriptor([]byte(tc.yaml))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// A socket probe is the fifth probe kind: it validates, names itself and
// targets the socket path.
func TestProbeSocketKindAndTarget(t *testing.T) {
	p := Probe{Socket: "/run/fake.sock"}
	require.NoError(t, p.Validate())
	assert.Equal(t, "socket", p.Kind())
	assert.Equal(t, "/run/fake.sock", p.Target())
}

func TestProbeKindAndTarget(t *testing.T) {
	cases := []struct {
		probe  Probe
		kind   string
		target string
	}{
		{Probe{File: "/a"}, "file", "/a"},
		{Probe{Dir: "/d"}, "dir", "/d"},
		{Probe{Glob: "/g/*.log"}, "glob", "/g/*.log"},
		{Probe{Cmd: "nginx -T"}, "cmd", "nginx -T"},
		{Probe{Socket: "/s"}, "socket", "/s"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.kind, tc.probe.Kind())
		assert.Equal(t, tc.target, tc.probe.Target())
		assert.NoError(t, tc.probe.Validate())
	}
}

// Optional template segments have their own failure modes; assert them at the
// compiler level because a descriptor can also reach them through a run step.
func TestTemplateToRegexpEdgeFailures(t *testing.T) {
	_, err := templateToRegexp("a [<path>")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unbalanced [")

	_, err = templateToRegexp("a [<path]")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unbalanced <")

	_, err = templateToRegexp("a <> b")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty <> placeholder")
}

func TestSortedSources(t *testing.T) {
	descs := []*Descriptor{{Source: "zeta"}, {Source: "alpha"}, {Source: "mid"}}
	assert.Equal(t, []string{"alpha", "mid", "zeta"}, SortedSources(descs))
	assert.Empty(t, SortedSources(nil))
}
