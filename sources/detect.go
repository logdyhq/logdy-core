package sources

import (
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

// Hit is one probe's outcome. Found is what the probe looked for; Readable says
// whether Logdy can actually read it — the two are deliberately distinct, the
// plan's first pitfall is "permission, not presence": a detection that finds
// /var/lib/docker but silently reads nothing is a support ticket, while one
// that says "present, not readable — add user to the docker group" is useful.
type Hit struct {
	Kind     string `json:"kind"`
	Target   string `json:"target"`
	Found    bool   `json:"found"`
	Readable bool   `json:"readable"`
	Hint     string `json:"hint,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Detection is the full detect result for one source: which probes hit, the
// candidate log paths resolved from its config, and the human-facing hint.
type Detection struct {
	Source      string   `json:"source"`
	Description string   `json:"description"`
	Tier        string   `json:"tier,omitempty"`
	ReadType    string   `json:"read_type,omitempty"`
	Matched     bool     `json:"matched"`
	Readable    bool     `json:"readable"`
	Hint        string   `json:"hint,omitempty"`
	Hits        []Hit    `json:"hits"`
	Candidates  []string `json:"candidates"`
	// Items are the concrete things the source can load right now (files on
	// disk, systemd units). A matched source with no items has nothing to
	// load — the honest answer to "is this really here?".
	Items []Item `json:"items"`
}

const defaultPermissionHint = "found but not readable — check file permissions or group membership"

// resolveTimeout bounds config introspection (nginx -T and friends fork a
// process — fine at detect time, never in a hot loop).
const resolveTimeout = 5 * time.Second

// Detect runs a descriptor's probes and, when something matched, resolves its
// candidate log paths. It never returns an error: a broken probe or an
// unresolvable config is reported in the result, because detection runs
// against arbitrary hosts and must not fail the service.
func Detect(d *Descriptor) Detection {
	det := Detection{
		Source:      d.Source,
		Description: d.Description,
		Tier:        d.Tier,
		ReadType:    string(d.Read.Type),
		// Never null on the wire: consumers (the sources panel) index into
		// these directly, and `hits: null` breaks naive clients.
		Hits:       []Hit{},
		Candidates: []string{},
	}

	// A push source is a listener: always available, nothing to probe.
	if len(d.Detect) == 0 {
		det.Matched = true
		det.Readable = true
		return det
	}

	for _, p := range d.Detect {
		hit := Hit{Kind: p.Kind(), Target: p.Target()}
		switch p.Kind() {
		case "file":
			hit.Found, hit.Readable, hit.Error = checkPath(p.Target(), false)
		case "dir":
			hit.Found, hit.Readable, hit.Error = checkPath(p.Target(), true)
		case "socket":
			hit.Found, hit.Readable, hit.Error = checkPath(p.Target(), false)
		case "glob":
			matches, _ := filepath.Glob(expandPath(p.Target()))
			hit.Found = len(matches) > 0
			for _, m := range matches {
				if _, readable, _ := checkPath(m, false); readable {
					hit.Readable = true
					break
				}
			}
		case "cmd":
			_, err := exec.LookPath(firstWord(p.Target()))
			hit.Found = err == nil
			hit.Readable = hit.Found
			if err != nil {
				hit.Error = err.Error()
			}
		}
		if hit.Found && !hit.Readable {
			hit.Hint = p.Hint
			if hit.Hint == "" {
				hit.Hint = defaultPermissionHint
			}
		}
		det.Hits = append(det.Hits, hit)
		if hit.Found {
			det.Matched = true
		}
		if hit.Readable {
			det.Readable = true
		}
		if hit.Hint != "" && det.Hint == "" {
			det.Hint = hit.Hint
		}
	}

	det.Items = Items(d)

	if det.Matched {
		det.Candidates = append(det.Candidates, Resolve(d)...)
		// Static read.paths join the report: the UI shows what will be read,
		// resolved and static paths alike.
		seen := map[string]bool{}
		for _, p := range det.Candidates {
			seen[p] = true
		}
		for _, p := range d.Read.Paths {
			p = expandPath(p)
			if p != "" && !strings.Contains(p, "${") && !seen[p] {
				det.Candidates = append(det.Candidates, p)
			}
		}
	}
	return det
}

// DetectAll runs Detect over every descriptor, keeping stable order.
func DetectAll(descs []*Descriptor) []Detection {
	out := make([]Detection, 0, len(descs))
	for _, d := range descs {
		out = append(out, Detect(d))
	}
	return out
}

// expandPath expands a leading ~ and $VARS in descriptor paths, so
// `~/.pm2/logs/*.log` and `$CATALINA_HOME/logs` work in descriptors. A
// variable that is not set stays literal (${VAR}): half-expanding
// `${APACHE_LOG_DIR}/access.log` into `/access.log` would invent a path.
func expandPath(p string) string {
	if p == "" {
		return p
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		// HOME is not always set (systemd units run with a minimal
		// environment), so fall back to the passwd entry before giving up
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			if u, uerr := user.Current(); uerr == nil {
				home = u.HomeDir
			}
		}
		if home != "" {
			p = filepath.Join(home, strings.TrimLeft(p[1:], `/\`))
		}
	}
	return os.Expand(p, func(v string) string {
		if val, ok := os.LookupEnv(v); ok {
			return val
		}
		return "${" + v + "}"
	})
}

// checkPath reports existence and readability of a path.
func checkPath(path string, wantDir bool) (found, readable bool, errMsg string) {
	path = expandPath(path)
	info, err := os.Stat(path)
	if err != nil {
		return false, false, ""
	}
	if wantDir && !info.IsDir() {
		return false, false, ""
	}
	f, err := os.Open(path)
	if err != nil {
		return true, false, err.Error()
	}
	f.Close()
	return true, true, ""
}

// Resolve runs the descriptor's resolve steps and returns the candidate log
// paths: static file globs expanded, plus every `path` field the template
// parses extracted from config dumps. Deduplicated, order preserved.
//
// Input steps (run/config/configs) accumulate their output: a descriptor can
// list several config globs and parse the concatenation, which is how
// apache's main config + vhosts or mysql's conf.d chain works. Comment lines
// (# and ;) are dropped before matching, so commented-out directives never
// become candidates.
func Resolve(d *Descriptor) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		// Normalize first (quotes, punctuation, non-path values), then
		// expand: a ${VAR} the environment resolves is a real path; one it
		// does not is dropped rather than half-expanded.
		p = expandPath(normalizeLogPath(p))
		if p == "" || strings.Contains(p, "${") || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}

	var output strings.Builder
	for _, step := range d.Resolve {
		switch {
		case step.Files != "":
			matches, err := filepath.Glob(expandPath(step.Files))
			if err != nil {
				utils.Logger.WithFields(logrus.Fields{"source": d.Source, "glob": step.Files, "error": err.Error()}).
					Warn("Resolving log paths failed")
				continue
			}
			for _, m := range matches {
				add(m)
			}
		case step.Run != "":
			output.WriteString(runResolveCommand(d.Source, step.Run))
			output.WriteByte('\n')
		case step.Config != "":
			data, err := os.ReadFile(expandPath(step.Config))
			if err != nil {
				utils.Logger.WithFields(logrus.Fields{"source": d.Source, "config": step.Config, "error": err.Error()}).
					Debug("Reading config for path resolution failed")
				continue
			}
			output.Write(data)
			output.WriteByte('\n')
		case step.Configs != "":
			matches, err := filepath.Glob(expandPath(step.Configs))
			if err != nil {
				utils.Logger.WithFields(logrus.Fields{"source": d.Source, "glob": step.Configs, "error": err.Error()}).
					Warn("Resolving log paths failed")
				continue
			}
			for _, m := range matches {
				if data, err := os.ReadFile(m); err == nil {
					output.Write(data)
					output.WriteByte('\n')
				}
			}
		}

		if step.Parse != "" {
			text := stripCommentLines(output.String())
			re, err := templateToRegexp(step.Parse)
			if err != nil {
				continue
			}
			for _, m := range re.FindAllStringSubmatch(text, -1) {
				for i, name := range re.SubexpNames() {
					if name == "path" && i < len(m) {
						add(m[i])
					}
				}
			}
		}
	}
	return out
}

// stripCommentLines drops full-line comments (# and ;, the ini convention)
// so a commented-out directive is never resolved as a log path.
func stripCommentLines(text string) string {
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "#") || strings.HasPrefix(t, ";") {
			continue
		}
		kept = append(kept, l)
	}
	return strings.Join(kept, "\n")
}

// normalizeLogPath cleans a path captured from a config dump: quotes and
// trailing punctuation stripped, and non-path values skipped — pipe programs
// (`|/usr/bin/rotatelogs …`), syslog targets and nginx's `access_log off;`
// are not files to tail. Environment expansion happens separately (see
// expandPath): ${APACHE_LOG_DIR}/access.log is a valid path to expand.
func normalizeLogPath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.Trim(p, `"'`)
	p = strings.TrimRight(p, ";,")
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "|") || strings.HasPrefix(p, "syslog:") || strings.HasPrefix(p, "syslog://") {
		return ""
	}
	if p == "off" {
		// nginx: `access_log off;` disables logging, it names no file.
		return ""
	}
	return p
}

// runResolveCommand runs a resolve command and captures stdout. The command
// runs through a shell so descriptors can use small pipelines; it is bounded
// by resolveTimeout and its failure is logged at debug — a missing config
// tool must never break detection.
func runResolveCommand(source, command string) string {
	ctx, cancel := context.WithTimeout(context.Background(), resolveTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if isWindows() {
		cmd = exec.CommandContext(ctx, "cmd", "/c", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	out, err := cmd.Output()
	if err != nil {
		utils.Logger.WithFields(logrus.Fields{"source": source, "command": command, "error": err.Error()}).
			Debug("Resolve command failed")
	}
	return string(out)
}

func firstWord(s string) string {
	if i := strings.IndexAny(s, " \t"); i > 0 {
		return s[:i]
	}
	return s
}

func isWindows() bool {
	return os.PathSeparator == '\\' && os.PathListSeparator == ';'
}
