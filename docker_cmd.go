package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/logdyhq/logdy-core/docker"
	"github.com/logdyhq/logdy-core/http"
	"github.com/logdyhq/logdy-core/modes"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

// dockerDefaultLayout is the layout `logdy docker` brings: which container a line
// came from, whether it is stdout or stderr, and the message itself, with both as
// facets so two containers can be told apart in one click.
var dockerDefaultLayout = []byte(`{
  "name": "docker",
  "settings": {
    "maxMessages": 5000,
    "leftColWidth": 280,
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
      "id": "container",
      "name": "Container",
      "width": 170,
      "faceted": true,
      "handlerTsCode": "(line: Message): CellHandler => { const origin = line.origin || {}; return { text: origin.container || origin.file || origin.port || '-' } }"
    },
    {
      "id": "stream",
      "name": "Stream",
      "width": 80,
      "faceted": true,
      "handlerTsCode": "(line: Message): CellHandler => { const stderr = line.log_type === 2; return { text: stderr ? 'stderr' : 'stdout', style: stderr ? { color: '#ff6b6b' } : {} } }"
    },
    {
      "id": "level",
      "name": "Level",
      "width": 80,
      "faceted": true,
      "handlerTsCode": "(line: Message): CellHandler => { const level = (line.origin || {}).level || ''; const err = ['emerg','alert','crit','critical','err','error','fatal','panic'].includes(level.toLowerCase()); const warn = ['warn','warning'].includes(level.toLowerCase()); return { text: level || '-', style: err ? { color: '#ff6b6b' } : (warn ? { color: '#f0b429' } : {}) } }"
    },
    {
      "id": "message",
      "name": "Message",
      "width": 620,
      "handlerTsCode": "(line: Message): CellHandler => { return { text: line.content || '-' } }"
    }
  ]
}`)

// dockerLister is the part of the docker source the terminal picker needs.
type dockerLister interface {
	List(ctx context.Context, all bool) ([]docker.Container, error)
}

// dockerAttacher is the part of the docker source the command uses once the
// containers are picked.
type dockerAttacher interface {
	Attach(ctx context.Context, refs []string, opts docker.LogOptions) docker.AttachResult
}

var dockerCmd = &cobra.Command{
	Use:   "docker [container1] [<container2> ... <containerN>]",
	Short: "Reads logs from Docker containers. Without arguments it lists the containers and asks which ones to follow. Example `logdy docker api db`",
	Long: `Reads logs from Docker containers into Logdy's buffer and serves them in the
web UI. Without container names Logdy lists the containers it can see and asks
which ones to follow, and the same picker is available in the web UI so
containers can be added while Logdy is running.

The daemon address comes from --host, then DOCKER_HOST, then the default local
socket (/var/run/docker.sock).`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return startDockerMode(cmd, args, os.Stdin, os.Stdout)
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		startWebServer(cmd)
	},
}

// startDockerMode wires the docker source into the process: it validates the
// daemon address, registers the source for the web UI and attaches the picked
// containers.
func startDockerMode(cmd *cobra.Command, args []string, in io.Reader, out io.Writer) error {
	hostFlag, _ := cmd.Flags().GetString("host")

	client, err := docker.NewClient(docker.ResolveHost(hostFlag))
	if err != nil {
		return err
	}

	source := modes.NewDockerSource(client, http.Ch)

	// Daemon lifecycle events are the alert stream (die, oom, restart,
	// health_status) and stats are opt-in metrics; both land in the same
	// buffer labelled source=docker.
	eventsOn, _ := cmd.Flags().GetBool("events")
	if eventsOn {
		source.EnableEvents()
	}
	statsOn, _ := cmd.Flags().GetBool("stats")
	if statsOn {
		source.EnableStats()
	}

	// RunE is also called directly by tests (and by any embedder), where cobra
	// has not filled the command context in yet.
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	// The UI asks the server whether docker is available; the source is what
	// makes it true, even before a single container is attached.
	config.Docker = source

	// Container logs arrive as raw JSON lines: without a layout the table would
	// show one opaque column and the sidebar "No facets defined". This is only a
	// default — a saved logdy.config.json replaces it.
	config.DefaultLayout = dockerDefaultLayout

	opts, err := dockerLogOptions(cmd)
	if err != nil {
		return err
	}

	all, _ := cmd.Flags().GetBool("all")

	picked := args
	if len(picked) == 0 {
		picked = pickDockerContainers(ctx, source, all, in, out, isTerminal(in))
	}

	if len(picked) == 0 {
		utils.Logger.Info("No container picked: open the web UI and choose them there")
		return nil
	}

	attachCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	result := source.Attach(attachCtx, picked, opts)

	for _, attachment := range result.Attached {
		utils.Logger.WithFields(logrus.Fields{
			"container": attachment.Name,
			"image":     attachment.Image,
			"tail":      attachment.Tail,
			"follow":    attachment.Follow,
		}).Info("Reading docker container logs")
	}

	for _, failure := range result.Failed {
		utils.Logger.WithFields(logrus.Fields{
			"container": failure.Ref,
			"error":     failure.Error,
		}).Warn("Could not read docker container logs")
	}

	return nil
}

// dockerLogOptions reads the log selection flags. The defaults load a bounded
// amount of history and then keep following: a container can have gigabytes of
// logs, and loading all of them by default would delay the UI for minutes.
func dockerLogOptions(cmd *cobra.Command) (docker.LogOptions, error) {
	tailValue, _ := cmd.Flags().GetString("tail")
	tail, err := parseDockerTail(tailValue)
	if err != nil {
		return docker.LogOptions{}, err
	}

	since, _ := cmd.Flags().GetString("since")
	noFollow, _ := cmd.Flags().GetBool("no-follow")

	return docker.LogOptions{
		Tail:       tail,
		Since:      since,
		Follow:     !noFollow,
		Stdout:     true,
		Stderr:     true,
		Timestamps: true,
	}, nil
}

// parseDockerTail accepts "all" (the whole history) or a line count.
func parseDockerTail(value string) (int, error) {
	value = strings.TrimSpace(strings.ToLower(value))

	switch value {
	case "all", "":
		return docker.AllLogs, nil
	}

	tail, err := strconv.Atoi(value)
	if err != nil || tail < 0 {
		return 0, fmt.Errorf("invalid --tail %q: use a non-negative number of lines or 'all'", value)
	}

	return tail, nil
}

// pickDockerContainers prints the daemon's containers and asks which ones to
// follow. It only prompts when interactive is set: piping `logdy docker` must
// not block waiting for an answer nobody can type, and neither must a test.
func pickDockerContainers(ctx context.Context, lister dockerLister, all bool, in io.Reader, out io.Writer, interactive bool) []string {
	if !interactive {
		return nil
	}

	containers, err := lister.List(ctx, all)
	if err != nil {
		fmt.Fprintf(out, "Could not list docker containers: %v\n", err)
		return nil
	}

	if len(containers) == 0 {
		fmt.Fprintln(out, "No docker containers found")
		return nil
	}

	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Docker containers:")
	for i, container := range containers {
		fmt.Fprintf(out, "  %2d) %-30s %-34s %s\n", i+1, container.Name, container.Image, container.Status)
	}
	fmt.Fprintln(out, "")
	fmt.Fprint(out, "Select containers to stream (e.g. 1,3 or all), leave empty to pick them in the web UI: ")

	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(out, "")
		return nil
	}

	selection, err := parseContainerSelection(line, containers)
	if err != nil {
		fmt.Fprintf(out, "%v\n", err)
		return nil
	}

	return selection
}

// parseContainerSelection turns "1,3", "2-4" or "all" into container names.
func parseContainerSelection(input string, containers []docker.Container) ([]string, error) {
	input = strings.TrimSpace(strings.ToLower(input))
	if input == "" {
		return nil, nil
	}

	if input == "all" || input == "*" {
		names := make([]string, 0, len(containers))
		for _, container := range containers {
			names = append(names, container.Name)
		}
		return names, nil
	}

	picked := make([]string, 0, len(containers))
	seen := map[int]bool{}

	add := func(index int) error {
		if index < 1 || index > len(containers) {
			return fmt.Errorf("invalid selection %d: there are %d containers", index, len(containers))
		}

		if seen[index] {
			return nil
		}

		seen[index] = true
		picked = append(picked, containers[index-1].Name)

		return nil
	}

	for _, part := range strings.FieldsFunc(input, func(r rune) bool { return r == ',' || r == ' ' }) {
		if part == "" {
			continue
		}

		lo, hi, isRange := strings.Cut(part, "-")
		if isRange {
			start, err := strconv.Atoi(strings.TrimSpace(lo))
			if err != nil {
				return nil, fmt.Errorf("invalid selection %q", part)
			}

			end, err := strconv.Atoi(strings.TrimSpace(hi))
			if err != nil {
				return nil, fmt.Errorf("invalid selection %q", part)
			}

			if end < start {
				start, end = end, start
			}

			for i := start; i <= end; i++ {
				if err := add(i); err != nil {
					return nil, err
				}
			}

			continue
		}

		index, err := strconv.Atoi(part)
		if err != nil {
			return nil, fmt.Errorf("invalid selection %q: use container numbers, a range like 2-4, or all", part)
		}

		if err := add(index); err != nil {
			return nil, err
		}
	}

	if len(picked) == 0 {
		return nil, fmt.Errorf("no container selected")
	}

	return picked, nil
}

// isTerminal reports whether r is an interactive terminal. Only a terminal can
// answer the picker's prompt.
func isTerminal(r io.Reader) bool {
	file, ok := r.(*os.File)
	if !ok {
		return false
	}

	info, err := file.Stat()
	if err != nil {
		return false
	}

	return info.Mode()&os.ModeCharDevice != 0
}
