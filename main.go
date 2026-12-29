package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/logdyhq/logdy-core/utils"

	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"

	"github.com/logdyhq/logdy-core/http"
	"github.com/logdyhq/logdy-core/modes"
)

var Version = "0.0.0"

var config *http.Config

// Seams for the side-effecting calls the commands make. Tests replace these to
// assert what a command does without starting servers, pipes or child processes.
var (
	consumeStdin        = modes.ConsumeStdin
	startCmd            = modes.StartCmd
	readFiles           = modes.ReadFiles
	followFiles         = modes.FollowFiles
	consumeStdinForward = modes.ConsumeStdinAndForwardToPort
	startSocketServers  = modes.StartSocketServers
	generateRandomData  = modes.GenerateRandomData

	cutByString     = modes.UtilsCutByString
	cutByLineNumber = modes.UtilsCutByLineNumber

	initializeClients = http.InitializeClients
	handleHttp        = func(config *http.Config, clients *http.ClientsStruct) {
		http.HandleHttp(config, clients, nil)
	}
	startWebserver = http.StartWebserver
	checkUpdates   = utils.CheckUpdatesAndPrintInfo
)

var rootCmd = &cobra.Command{
	Use:     "logdy [command]",
	Short:   "Logdy",
	Version: Version,
	Long: `Visit https://logdy.dev for more info!
Logdy is a hackable web UI for all kinds of logs produced locally. 
Break free from the terminal and stream your logs in any format to a web UI 
where you can filter and browse well formatted application output.
	`,
	Run: func(cmd *cobra.Command, args []string) {
		// by default, `stdin` mode will run if [command] is not provided
		if len(args) == 0 {
			utils.Logger.Info("Listen to stdin (from pipe)")
			go consumeStdin(http.Ch)
			startWebServer(cmd)
		}
	},
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		parseConfig(cmd)

		verbose, _ := cmd.Flags().GetBool("verbose")
		utils.SetLoggerLevel(verbose)
	},
}

var listenStdCmd = &cobra.Command{
	Use:   "stdin [command]",
	Short: "Listens to STDOUT/STDERR of a provided command. Example `logdy stdin \"npm run dev\"`",
	Long:  ``,
	Run: func(cmd *cobra.Command, args []string) {
		if len(args) == 0 {
			utils.Logger.Info("Listen to stdin (from pipe)")
			go consumeStdin(http.Ch)
		} else {
			utils.Logger.WithFields(logrus.Fields{
				"cmd": args[0],
			}).Info("Listen to command stdout")
			arg := strings.Split(args[0], " ")
			startCmd(http.Ch, arg[0], arg[1:])
		}
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		startWebServer(cmd)
	},
}

var followCmd = &cobra.Command{
	Use:   "follow <file1> [<file2> ... <fileN>]",
	Short: "Follows lines added to files. Example `logdy follow foo.log /var/log/bar.log`",
	Long:  ``,
	Args:  cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		initializeClients(*config)
		fullRead, _ := cmd.Flags().GetBool("full-read")

		if fullRead {
			readFiles(http.Ch, args)
		}

		followFiles(http.Ch, args)
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		startWebServer(cmd)
	},
}

var forwardCmd = &cobra.Command{
	Use:   "forward <port>",
	Short: "Forwards the STDIN to a specified port, example `tail -f file.log | logdy forward 8123`",
	Long:  ``,
	Args:  cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		ip, _ := cmd.Flags().GetString("ip")

		consumeStdinForward(ip, args[0])
	},
}

var UtilsCmd = &cobra.Command{
	Use:   "utils",
	Short: "A set of utility commands that help working with large files",
}

var utilsCutByStringCmd = &cobra.Command{
	Use:   "cut-by-string <file> <start> <end> {case-insensitive = true} {out-file = ''}",
	Short: "A utility that cuts a file by a start and end string into a new file or standard output.",
	Long:  ``,
	Args:  cobra.MinimumNArgs(3),
	Run: func(cmd *cobra.Command, args []string) {
		utils.SetLoggerDiscard(true)
		cutByString(utils.AString(args, 0, ""), utils.AString(args, 1, ""), utils.AString(args, 2, ""),
			utils.ABool(args, 3, true), utils.AString(args, 4, ""), "", 0)
	},
}
var utilsCutByLineNumberCmd = &cobra.Command{
	Use:   "cut-by-line-number <file> <count> <offset> {out-file = ''}",
	Short: "A utility that cuts a file by a line number count and offset into a new file or standard output.",
	Long:  ``,
	Args:  cobra.MinimumNArgs(3),
	Run: func(cmd *cobra.Command, args []string) {
		utils.SetLoggerDiscard(true)

		cutByLineNumber(utils.AString(args, 0, ""), utils.AInt(args, 1, 0), utils.AInt(args, 2, 0), utils.AString(args, 3, ""))
	},
}

var utilsCutByDateCmd = &cobra.Command{
	Use:   "cut-by-date <file> <start> <end> <date-format> <search-offset> {out-file = ''}",
	Short: "A utility that cuts a file by a start and end date into a new file or standard output.",
	Long:  ``,
	Args:  cobra.MinimumNArgs(5),
	Run: func(cmd *cobra.Command, args []string) {
		utils.SetLoggerDiscard(true)

		cutByString(utils.AString(args, 0, ""), utils.AString(args, 1, ""), utils.AString(args, 2, ""), false,
			utils.AString(args, 5, ""), utils.AString(args, 3, ""), utils.AInt(args, 4, 0))
	},
}

var listenSocketCmd = &cobra.Command{
	Use:   "socket <port1> [<port2> ... <portN>]",
	Short: "Sets up a port to listen on for incoming log messages. Example `logdy socket 8233`. You can setup multiple ports `logdy socket 8123 8124 8125`",
	Long:  ``,
	Args:  cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		ip, _ := cmd.Flags().GetString("ip")
		go startSocketServers(http.Ch, ip, args)
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		startWebServer(cmd)
	},
}

var demoSocketCmd = &cobra.Command{
	Use:   "demo [number]",
	Short: "Starts a demo mode, random logs will be produced, the [number] defines a number of messages produced per second",
	Long:  ``,
	Run: func(cmd *cobra.Command, args []string) {
		produceJson := !cmd.Flag("sample-text").Changed
		num := 1
		if len(args) == 1 {
			var err error
			num, err = strconv.Atoi(args[0])
			if err != nil {
				panic(err)
			}
		}

		go generateRandomData(produceJson, num, http.Ch, context.Background())
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		startWebServer(cmd)
	},
}

func startWebServer(cmd *cobra.Command) {
	utils.Logger.Debug("Starting webserver")

	noupdates, _ := cmd.Flags().GetBool("no-updates")
	if !noupdates && Version != "0.0.0" {
		go checkUpdates(Version)
	}

	if !config.AnalyticsDisabled {
		utils.Logger.Warn("No opt-out from analytics, we'll be receiving anonymous usage data, which will be used to improve the product. To opt-out use the flag --no-analytics.")
	}

	handleHttp(config, initializeClients(*config))
	startWebserver(config)
}

func init() {
	utils.InitLogger()
	http.InitChannel()
	// the OpenAPI document the server serves reports the build it came from
	http.BuildVersion = Version

	rootCmd.AddCommand(UtilsCmd)
	UtilsCmd.AddCommand(utilsCutByStringCmd)
	UtilsCmd.AddCommand(utilsCutByDateCmd)
	UtilsCmd.AddCommand(utilsCutByLineNumberCmd)

	rootCmd.PersistentFlags().StringP("port", "p", "8080", "Port on which the Web UI will be served (env: LOGDY_PORT)")
	rootCmd.PersistentFlags().StringP("ui-ip", "", "127.0.0.1", "Bind Web UI server to a specific IP address (env: LOGDY_UI_IP)")
	rootCmd.PersistentFlags().StringP("ui-path", "", "", "Serve the Web UI under a subpath, for example /logdy (env: LOGDY_UI_PATH)")
	rootCmd.PersistentFlags().StringP("ui-pass", "", "", "Password that will be used to authenticate in the UI (env: LOGDY_UI_PASS)")
	rootCmd.PersistentFlags().StringP("cors-origin", "", "", "Comma-separated origins (scheme://host[:port]) whose browser pages may call the API and the WebSocket, e.g. https://app.example (env: LOGDY_CORS_ORIGIN)")
	rootCmd.PersistentFlags().StringP("ui-title", "", "", "Title of the Web UI, shown in the browser tab (env: LOGDY_UI_TITLE)")
	rootCmd.PersistentFlags().StringP("config", "", "", "Path to a file where a config (json) for the UI is located (env: LOGDY_CONFIG)")
	rootCmd.PersistentFlags().StringP("append-to-file", "", "", "Path to a file where message logs will be appended, the file will be created if it doesn't exist (env: LOGDY_APPEND_TO_FILE)")
	rootCmd.PersistentFlags().StringP("rotate-file-size", "", "", "If set, how big the file can grow before being rotated, used K/M/G to describe the size, example: 15M -> 15 megabytes (env: LOGDY_ROTATE_FILE_SIZE)")
	rootCmd.PersistentFlags().StringP("api-key", "", "", "API key (send as a header "+http.API_KEY_HEADER_NAME+") (env: LOGDY_API_KEY)")
	rootCmd.PersistentFlags().StringP("ai-instances", "", "", "OpenAI-compatible endpoints for the copilot: a JSON array of {name, baseURL, model, apiKey}; the picker shows the names and models, the keys stay here (env: LOGDY_AI_INSTANCES)")
	rootCmd.PersistentFlags().StringP("ai-dir", "", "logdy-ai", "Directory for the copilot's server-side state: the conversations (sessions/) and the shared memory (memory.json) (env: LOGDY_AI_DIR)")
	rootCmd.PersistentFlags().BoolP("ai-memory", "", true, "Let the copilot keep a shared, agent-managed memory across conversations (default on; false disables the prompt appendix, the memory_update tool and api/ai/memory)")
	rootCmd.PersistentFlags().BoolP("ai-sessions", "", true, "Keep the copilot's conversations on the server, under --ai-dir (default on; false keeps them in the browser tab's memory only)")
	rootCmd.PersistentFlags().StringP("ai-redact", "", "", "Redact secrets before the copilot sends log data to the model: comma-separated presets (aws, basic, bearer, email, jwt, keyvalue, privatekey) and/or a JSON array of \"name\" preset strings and {name, pattern} regex objects (env: LOGDY_AI_REDACT)")
	rootCmd.PersistentFlags().StringP("ai-budget", "", "0", "Daily copilot budget in USD (0 = no limit); priced from the instances' priceIn/priceOut (USD per 1M tokens) in --ai-instances (env: LOGDY_AI_BUDGET)")

	rootCmd.PersistentFlags().Int64P("bulk-window", "", 100, "A time window during which log messages are gathered and send in a bulk to a client. Decreasing this window will improve the 'real-time' feeling of messages presented on the screen but could decrease UI performance")
	rootCmd.PersistentFlags().Int("gogc", 100, "Go GC target percentage. Lower keeps less heap slack (a busy buffer at 100 keeps roughly 2x the live heap) at the cost of more GC work during loads. (env: LOGDY_GOGC)")
	rootCmd.PersistentFlags().Int64P("max-message-count", "", 1_000_000, "Max number of messages that will be stored in a buffer for further retrieval. On buffer overflow, oldest messages will be removed.")
	rootCmd.PersistentFlags().StringP("buffer-size", "", "32M", "Max amount of memory used by the message buffer, in bytes or with a K/M/G suffix. On buffer overflow, oldest messages are removed. The item cap (--max-message-count) still applies. (env: LOGDY_BUFFER_SIZE)")
	rootCmd.PersistentFlags().StringP("max-source-share", "", "0.5", "How much of the message buffer a single source may hold (0-1] before it starts rotating its own tail instead of evicting other sources' records (env: LOGDY_MAX_SOURCE_SHARE)")
	rootCmd.PersistentFlags().StringP("source-max-lines", "", "0", "Optional cap on how many lines a single source keeps in the buffer (0 = unlimited) (env: LOGDY_SOURCE_MAX_LINES)")
	rootCmd.PersistentFlags().StringP("content-dir", "", "logdy-content", "Directory for the on-disk content store: record bodies live here and the buffer keeps lean rows (env: LOGDY_CONTENT_DIR)")
	rootCmd.PersistentFlags().StringP("source-max-age", "", "0", "Optional age limit for loading a source's lines, e.g. 30d or 720h (0 = unlimited) (env: LOGDY_SOURCE_MAX_AGE)")
	rootCmd.PersistentFlags().BoolP("source-reaper", "", true, "Clear the message buffer after a period without any data read; attached sources keep following (default on)")
	rootCmd.PersistentFlags().BoolP("pprof", "", false, "Expose pprof debug endpoints on 127.0.0.1:6060 (heap/goroutine dumps can contain logs and secrets)")
	rootCmd.PersistentFlags().StringP("source-reaper-idle", "", "10m", "How long the buffer waits without a data read before the reaper clears it (env: LOGDY_SOURCE_REAPER_IDLE)")
	rootCmd.PersistentFlags().BoolP("verbose", "v", false, "Verbose logs")
	rootCmd.PersistentFlags().BoolP("disable-ansi-code-stripping", "", false, "Use this flag to disable Logdy from stripping ANSI sequence codes")
	rootCmd.PersistentFlags().BoolP("append-to-file-raw", "", false, "When 'append-to-file' is set, raw lines without metadata will be saved to a file")
	rootCmd.PersistentFlags().BoolP("no-analytics", "n", false, "Opt-out from sending anonymous analytical data that helps improve Logdy")
	rootCmd.PersistentFlags().BoolP("no-updates", "u", false, "Opt-out from checking updates on program startup")
	rootCmd.PersistentFlags().BoolP("fallthrough", "t", false, "Will fallthrough all of the stdin received to the terminal as is (will display incoming messages)")

	rootCmd.AddCommand(listenStdCmd)

	listenSocketCmd.PersistentFlags().StringP("ip", "", "", "IP address to listen to, leave empty to listen on all IP addresses")
	rootCmd.AddCommand(listenSocketCmd)

	forwardCmd.PersistentFlags().StringP("ip", "", "", "IP address to forward to, leave empty to forward to the local system")
	rootCmd.AddCommand(forwardCmd)

	demoSocketCmd.PersistentFlags().BoolP("sample-text", "", true, "By default demo data will produce JSON, use this flag to produce raw text")
	rootCmd.AddCommand(demoSocketCmd)

	followCmd.Flags().BoolP("full-read", "", false, "Whether the the file(s) should be read entirely")
	rootCmd.AddCommand(followCmd)

	dockerCmd.Flags().StringP("host", "", "", "Docker daemon address, for example unix:///var/run/docker.sock or tcp://127.0.0.1:2375 (env: DOCKER_HOST)")
	dockerCmd.Flags().BoolP("all", "a", false, "Include stopped containers when listing them")
	dockerCmd.Flags().StringP("tail", "", "1000", "How many historical log lines to load per container before following, or 'all'")
	dockerCmd.Flags().StringP("since", "", "", "Only load logs newer than the given duration (10m) or RFC3339 timestamp")
	dockerCmd.Flags().BoolP("no-follow", "", false, "Load the selected logs and stop following new lines (snapshot mode)")
	dockerCmd.Flags().BoolP("events", "", true, "Stream daemon lifecycle events (die, oom, restart, health_status) into the buffer")
	dockerCmd.Flags().BoolP("stats", "", false, "Stream container resource stats (CPU/mem/net, one record per 5s) for attached containers")
	rootCmd.AddCommand(dockerCmd)

}

func main() {
	os.Exit(run())
}

// run executes the command tree and returns the process exit code, so tests can
// exercise main's behaviour without exiting the test binary.
func run() int {
	utils.SetLoggerDiscard(false)

	if err := rootCmd.Execute(); err != nil {
		fmt.Println(err)
		return 1
	}

	utils.Logger.Debug("Exiting")

	return 0
}
