package main

import (
	"fmt"
	"github.com/logdyhq/logdy-core/contentstore"
	"io"
	"os"
	"strings"

	"github.com/logdyhq/logdy-core/http"
	"github.com/logdyhq/logdy-core/sources"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

// serviceDefaultLayout is the layout `logdy service` brings: which source and
// service produced a line, its level, and the message — source, service and
// level as facets so a mixed buffer can be narrowed in one click.
var serviceDefaultLayout = []byte(`{
  "name": "service",
  "settings": {
    "maxMessages": 5000,
    "leftColWidth": 320,
    "drawerColWidth": 900,
    "entriesOrder": "desc",
    "middlewares": []
  },
  "columns": [
    {
      "id": "time",
      "name": "Time",
      "width": 110,
      "handlerTsCode": "(line: Message): CellHandler => { const d = new Date(line.ts); return { text: d.toISOString().slice(11, 23) } }"
    },
    {
      "id": "source",
      "name": "Source",
      "width": 110,
      "faceted": true,
      "handlerTsCode": "(line: Message): CellHandler => { const o = line.origin || {}; return { text: o.source || o.container || o.file || o.port || '-' } }"
    },
    {
      "id": "service",
      "name": "Service",
      "width": 170,
      "faceted": true,
      "handlerTsCode": "(line: Message): CellHandler => { const o = line.origin || {}; return { text: o.service || o.unit || o.container || '-' } }"
    },
    {
      "id": "level",
      "name": "Level",
      "width": 90,
      "faceted": true,
      "handlerTsCode": "(line: Message): CellHandler => { const level = (line.origin || {}).level || ''; const err = ['emerg','alert','crit','critical','err','error','fatal','panic'].includes(level.toLowerCase()); const warn = ['warn','warning'].includes(level.toLowerCase()); return { text: level || '-', style: err ? { color: '#ff6b6b' } : (warn ? { color: '#f0b429' } : {}) } }"
    },
    {
      "id": "message",
      "name": "Message",
      "width": 560,
      "handlerTsCode": "(line: Message): CellHandler => { return { text: line.content || '-' } }"
    }
  ]
}`)

// Seams for the side-effecting parts of the service mode, so tests can assert
// behaviour without touching the host's real log sources.
var (
	sourcesLoad       = sources.Load
	sourcesNewManager = sources.NewManager
)

var serviceCmd = &cobra.Command{
	Use:   "service [files...]",
	Short: "Runs Logdy as a log service: detects local log sources (docker, pm2, nginx, apache, mongodb, custom files) and streams the attached ones into the web UI",
	Long: `Runs Logdy as a long-lived log service. On startup it detects the log
sources present on this host (docker, journald, pm2, nginx, apache, mongodb,
kubernetes files, rsyslog, custom files and more), reports what it found —
including sources that are present but not readable — and streams the attached
sources into the web UI.

Files or globs given as arguments are offered as the ` + "`files`" + ` source: a custom log
location the built-ins do not know about, pickable in the Sources panel and
loadable like any other source. A directory means every file directly inside it.

Detected sources can be attached from the web UI while Logdy runs, the same
way containers are picked with ` + "`logdy docker`" + `.

Sources are described by small YAML descriptors: the built-in set ships in the
binary, and /etc/logdy/sources.d/ (or --sources) overrides or extends it. Piping
into Logdy keeps working unchanged: ` + "`tail -f app.log | logdy`" + `.

Examples:
  logdy service                          # detect everything, attach from the UI
  logdy service --auto                   # detect and attach every readable source
  logdy service --attach nginx,pm2       # attach specific sources at startup
  logdy service --detect-only            # print the detection report and exit
  logdy service /var/log/app.log         # also offer this file in the Sources panel
  logdy service "/opt/logs/*.log" /srv   # a glob and a directory ("all its files")`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return startServiceMode(cmd, args, os.Stdout)
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		// --detect-only is a report command: it must exit without a server.
		if detectOnly, _ := cmd.Flags().GetBool("detect-only"); detectOnly {
			return
		}
		startWebServer(cmd)
	},
}

// startServiceMode wires the source registry into the process: loads
// descriptors, runs detection, prints the report and attaches the requested
// sources.
func startServiceMode(cmd *cobra.Command, files []string, out io.Writer) error {
	sourcesDir, _ := cmd.Flags().GetString("sources")
	if !cmd.Flags().Changed("sources") {
		if env := os.Getenv("LOGDY_SOURCES"); env != "" {
			sourcesDir = env
		}
	}
	attach, _ := cmd.Flags().GetStringSlice("attach")
	auto, _ := cmd.Flags().GetBool("auto")
	detectOnly, _ := cmd.Flags().GetBool("detect-only")

	reg, err := sourcesLoad(sourcesDir)
	if err != nil {
		return err
	}

	// Files named on the command line become the `files` source: a custom
	// location the built-ins do not cover, listed and loadable like any other.
	filesDesc, err := sources.FilesDescriptor(files)
	if err != nil {
		return err
	}
	if filesDesc != nil {
		reg.Register(filesDesc)
	}

	mgr := sourcesNewManager(http.Ch, reg)
	// rows of plain tailed files reference their bytes in place; the store
	// only holds copies of what the pipeline rewrote (ANSI, parsed content)
	mgr.Sources = contentstore.DefaultSources

	detections := mgr.Detect()
	printDetectionReport(out, detections, reg)

	// The report lists matched sources only; a path given on the command line
	// that matches no file would otherwise vanish without a word.
	if filesDesc != nil {
		for _, p := range sources.FilesWithoutMatches(filesDesc) {
			utils.Logger.WithFields(logrus.Fields{"files": p}).Warn("No files matched")
			fmt.Fprintf(out, "  ! %s matched no files\n", p)
		}
	}

	if detectOnly {
		return nil
	}

	// The UI asks the server whether native sources are available; the
	// manager is what makes it true, before a single source is attached.
	config.Sources = mgr
	config.DefaultLayout = serviceDefaultLayout

	toAttach := map[string]bool{}
	for _, name := range attach {
		for _, part := range strings.Split(name, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				toAttach[part] = true
			}
		}
	}
	if auto {
		for _, det := range detections {
			if det.Matched && det.Readable && det.Candidates != nil {
				toAttach[det.Source] = true
			}
		}
	}

	known := map[string]bool{}
	for _, det := range detections {
		known[det.Source] = true
		if !toAttach[det.Source] {
			continue
		}
		info, err := mgr.Attach(det.Source)
		if err != nil {
			utils.Logger.WithFields(logrus.Fields{"source": det.Source, "error": err.Error()}).
				Warn("Attaching source failed")
			fmt.Fprintf(out, "  ✗ %-12s %v\n", det.Source, err)
			continue
		}
		fmt.Fprintf(out, "  ✓ %-12s reading %s\n", info.Source, strings.Join(info.Paths, ", "))
	}

	// Names asked for but not in the registry are reported, never dropped
	// silently — the plan's "permission, not presence" rule applied to typos.
	for name := range toAttach {
		if !known[name] {
			utils.Logger.WithFields(logrus.Fields{"source": name}).Warn("Unknown source in --attach")
			fmt.Fprintf(out, "  ✗ %-12s unknown source (add a descriptor in %s)\n", name, sourcesDir)
		}
	}

	return nil
}

// printDetectionReport writes the human-facing detection summary: matched
// sources with their candidate log paths, and matched-but-unreadable sources
// with the permission hint — never silently "nothing found".
func printDetectionReport(out io.Writer, detections []sources.Detection, reg *sources.Registry) {
	fmt.Fprintf(out, "Detected log sources:\n")
	any := false
	for _, det := range detections {
		if !det.Matched {
			continue
		}
		any = true
		status := "readable"
		if !det.Readable {
			status = "not readable"
		}
		fmt.Fprintf(out, "  • %-12s %-12s %s\n", det.Source, "("+status+")", det.Description)
		if det.Hint != "" {
			fmt.Fprintf(out, "      %s\n", det.Hint)
		}
		for _, p := range det.Candidates {
			fmt.Fprintf(out, "      %s\n", p)
		}
		if from, ok := reg.OverriddenFrom(det.Source); ok {
			fmt.Fprintf(out, "      (descriptor overridden from %s)\n", from)
		}
	}
	if !any {
		fmt.Fprintf(out, "  (none — add descriptors in /etc/logdy/sources.d/ or use `logdy follow <files>`)\n")
	}
}

func init() {
	serviceCmd.Flags().StringP("sources", "", "/etc/logdy/sources.d", "Directory with YAML source descriptors that extend or override the built-in set (env: LOGDY_SOURCES)")
	serviceCmd.Flags().StringSliceP("attach", "", nil, "Sources to attach at startup, comma separated (default: attach from the web UI)")
	serviceCmd.Flags().BoolP("auto", "", false, "Attach every detected readable source at startup")
	serviceCmd.Flags().BoolP("detect-only", "", false, "Print the detection report and exit without starting the web UI")
	// Positional arguments are files to offer as the `files` source. Piping
	// into Logdy keeps working as before; the args are what `logdy service`
	// reads, so a typo in a path is reported instead of silently ignored.
	rootCmd.AddCommand(serviceCmd)
}
