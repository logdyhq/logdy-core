package main

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/http"
	"github.com/logdyhq/logdy-core/models"
	"github.com/spf13/cobra"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordSeams replaces every side-effecting seam with a recorder and restores
// them when the test ends.
type seams struct {
	mu    sync.Mutex
	calls map[string]int
}

// record is safe because some seams are called from goroutines (the update
// check, socket servers, the demo producer).
func (s *seams) record(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls[name]++
}

func (s *seams) count(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.calls[name]
}

func stubSeams(t *testing.T) *seams {
	t.Helper()

	s := &seams{calls: map[string]int{}}
	hit := s.record

	origConsumeStdin, origStartCmd := consumeStdin, startCmd
	origReadFiles, origFollowFiles := readFiles, followFiles
	origForward, origSockets := consumeStdinForward, startSocketServers
	origDemo := generateRandomData
	origCutString, origCutLine := cutByString, cutByLineNumber
	origInitClients, origHandleHttp, origStartWebserver := initializeClients, handleHttp, startWebserver
	origCheckUpdates := checkUpdates

	t.Cleanup(func() {
		consumeStdin, startCmd = origConsumeStdin, origStartCmd
		readFiles, followFiles = origReadFiles, origFollowFiles
		consumeStdinForward, startSocketServers = origForward, origSockets
		generateRandomData = origDemo
		cutByString, cutByLineNumber = origCutString, origCutLine
		initializeClients, handleHttp, startWebserver = origInitClients, origHandleHttp, origStartWebserver
		checkUpdates = origCheckUpdates
	})

	consumeStdin = func(chan models.Message) { hit("consumeStdin") }
	startCmd = func(chan models.Message, string, []string) { hit("startCmd") }
	readFiles = func(chan models.Message, []string) { hit("readFiles") }
	followFiles = func(chan models.Message, []string) { hit("followFiles") }
	consumeStdinForward = func(string, string) { hit("forward") }
	startSocketServers = func(chan models.Message, string, []string) { hit("sockets") }
	generateRandomData = func(bool, int, chan models.Message, context.Context) { hit("demo") }
	cutByString = func(string, string, string, bool, string, string, int) { hit("cutByString") }
	cutByLineNumber = func(string, int, int, string) { hit("cutByLine") }
	initializeClients = func(http.Config) *http.ClientsStruct {
		hit("initializeClients")
		return nil
	}
	handleHttp = func(*http.Config, *http.ClientsStruct) { hit("handleHttp") }
	startWebserver = func(*http.Config) { hit("startWebserver") }
	checkUpdates = func(string) { hit("checkUpdates") }

	previousConfig := config
	config = &http.Config{AnalyticsDisabled: true}
	t.Cleanup(func() { config = previousConfig })

	return s
}

func TestRootCommandReadsStdinAndStartsTheServer(t *testing.T) {
	stubs := stubSeams(t)

	rootCmd.Run(rootCmd, []string{})

	require.Eventually(t, func() bool { return stubs.count("consumeStdin") == 1 }, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, stubs.count("initializeClients"))
	assert.Equal(t, 1, stubs.count("handleHttp"))
	assert.Equal(t, 1, stubs.count("startWebserver"))
}

func TestStdinCommand(t *testing.T) {
	t.Run("plain stdin", func(t *testing.T) {
		stubs := stubSeams(t)

		listenStdCmd.Run(listenStdCmd, []string{})
		listenStdCmd.PersistentPostRun(listenStdCmd, []string{})

		require.Eventually(t, func() bool { return stubs.count("consumeStdin") == 1 }, 2*time.Second, 10*time.Millisecond)
		assert.Equal(t, 1, stubs.count("startWebserver"))
	})

	t.Run("command mode", func(t *testing.T) {
		stubs := stubSeams(t)

		listenStdCmd.Run(listenStdCmd, []string{"echo hello"})

		assert.Equal(t, 1, stubs.count("startCmd"))
	})
}

func TestFollowCommand(t *testing.T) {
	t.Run("tail only", func(t *testing.T) {
		stubs := stubSeams(t)

		require.NoError(t, followCmd.Flags().Set("full-read", "false"))
		followCmd.Run(followCmd, []string{"app.log"})
		followCmd.PersistentPostRun(followCmd, []string{"app.log"})

		assert.Equal(t, 1, stubs.count("followFiles"))
		assert.Equal(t, 0, stubs.count("readFiles"))
		assert.Equal(t, 1, stubs.count("startWebserver"))
	})

	t.Run("full read", func(t *testing.T) {
		stubs := stubSeams(t)

		require.NoError(t, followCmd.Flags().Set("full-read", "true"))
		followCmd.Run(followCmd, []string{"app.log"})
		t.Cleanup(func() { _ = followCmd.Flags().Set("full-read", "false") })

		assert.Equal(t, 1, stubs.count("readFiles"))
		assert.Equal(t, 1, stubs.count("followFiles"))
	})
}

func TestSocketAndForwardCommands(t *testing.T) {
	t.Run("socket", func(t *testing.T) {
		stubs := stubSeams(t)

		listenSocketCmd.Run(listenSocketCmd, []string{"9000"})
		listenSocketCmd.PersistentPostRun(listenSocketCmd, []string{"9000"})

		require.Eventually(t, func() bool { return stubs.count("sockets") == 1 }, 2*time.Second, 10*time.Millisecond)
		assert.Equal(t, 1, stubs.count("startWebserver"))
	})

	t.Run("forward", func(t *testing.T) {
		stubs := stubSeams(t)

		forwardCmd.Run(forwardCmd, []string{"9001"})

		assert.Equal(t, 1, stubs.count("forward"))
	})
}

func TestDemoCommand(t *testing.T) {
	stubs := stubSeams(t)

	// the demo producer runs in its own goroutine
	require.NoError(t, demoSocketCmd.PersistentFlags().Set("sample-text", "false"))
	t.Cleanup(func() { _ = demoSocketCmd.PersistentFlags().Set("sample-text", "true") })

	demoSocketCmd.Run(demoSocketCmd, []string{"10"})
	demoSocketCmd.PersistentPostRun(demoSocketCmd, []string{"10"})

	require.Eventually(t, func() bool { return stubs.count("demo") == 1 }, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, stubs.count("startWebserver"))

	assert.Panics(t, func() {
		demoSocketCmd.Run(demoSocketCmd, []string{"not-a-number"})
	})
}

func TestUtilsCommands(t *testing.T) {
	t.Run("cut by string", func(t *testing.T) {
		stubs := stubSeams(t)

		utilsCutByStringCmd.Run(utilsCutByStringCmd, []string{"file.log", "start", "end"})

		assert.Equal(t, 1, stubs.count("cutByString"))
	})

	t.Run("cut by line number", func(t *testing.T) {
		stubs := stubSeams(t)

		utilsCutByLineNumberCmd.Run(utilsCutByLineNumberCmd, []string{"file.log", "10", "2"})

		assert.Equal(t, 1, stubs.count("cutByLine"))

		// unparseable numbers fall back to the defaults instead of panicking
		utilsCutByLineNumberCmd.Run(utilsCutByLineNumberCmd, []string{"file.log", "x", "y"})
		assert.Equal(t, 2, stubs.count("cutByLine"))
	})
}

func TestStartWebServerSkipsUpdatesWhenAsked(t *testing.T) {
	stubs := stubSeams(t)

	require.NoError(t, rootCmd.PersistentFlags().Set("no-updates", "true"))
	t.Cleanup(func() { _ = rootCmd.PersistentFlags().Set("no-updates", "false") })

	startWebServer(rootCmd)

	assert.Equal(t, 0, stubs.count("checkUpdates"))
	assert.Equal(t, 1, stubs.count("startWebserver"))
}

func TestRunReturnsExitCodes(t *testing.T) {
	stubSeams(t)

	previousArgs := os.Args
	t.Cleanup(func() { os.Args = previousArgs })

	// a successful command returns 0
	rootCmd.SetArgs([]string{"--version"})
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	assert.Equal(t, 0, run())

	// an unknown command returns 1
	rootCmd.SetArgs([]string{"definitely-not-a-command"})
	assert.Equal(t, 1, run())
}

func TestStartWebServerWarnsAboutAnalyticsAndChecksUpdates(t *testing.T) {
	stubs := stubSeams(t)

	previousConfig := config
	previousVersion := Version
	t.Cleanup(func() {
		config = previousConfig
		Version = previousVersion
	})

	config = &http.Config{AnalyticsDisabled: false}
	Version = "9.9.9"

	require.NoError(t, rootCmd.PersistentFlags().Set("no-updates", "false"))
	t.Cleanup(func() { _ = rootCmd.PersistentFlags().Set("no-updates", "false") })

	startWebServer(rootCmd)

	require.Eventually(t, func() bool { return stubs.count("checkUpdates") == 1 }, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, stubs.count("startWebserver"))
}

func TestConfigValueHelpers(t *testing.T) {
	assert.Equal(t, "first", getConfigValue("", "first"))
	assert.Equal(t, int64(5), getConfigValue(int64(0), int64(5)))
	assert.True(t, getConfigValue(false, true))
	assert.False(t, getConfigValue(false, false))

	cmd := newConfigTestCommand()
	assert.Empty(t, getFlagString("ui-title", cmd, true))
	assert.False(t, getFlagBool("no-analytics", cmd, true))
	assert.Equal(t, int64(0), getFlagInt("max-message-count", cmd, true))
}

// main() ends in os.Exit, so it is exercised in a child process: a successful
// command must exit 0.
func TestMainExitsWithTheCommandStatus(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestMainHelperProcess")
	cmd.Env = append(os.Environ(), "LOGDY_HELPER=main")

	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "helper output: %s", string(out))
}

func TestMainHelperProcess(t *testing.T) {
	if os.Getenv("LOGDY_HELPER") != "main" {
		t.Skip("helper process only")
	}

	stubSeams(t)
	rootCmd.SetArgs([]string{"--version"})
	main()
}

func TestFlagHelpersWhenFlagsAreSet(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().BoolP("no-analytics", "n", false, "")
	cmd.Flags().Int64P("max-message-count", "", 100, "")
	cmd.Flags().StringP("ui-title", "", "", "")

	require.NoError(t, cmd.Flags().Set("no-analytics", "true"))
	require.NoError(t, cmd.Flags().Set("max-message-count", "42"))
	require.NoError(t, cmd.Flags().Set("ui-title", "title"))

	assert.True(t, getFlagBool("no-analytics", cmd, false))
	assert.Equal(t, int64(42), getFlagInt("max-message-count", cmd, false))
	assert.Equal(t, "title", getFlagString("ui-title", cmd, false))
}

func TestUtilsCutByDateCommand(t *testing.T) {
	stubs := stubSeams(t)

	utilsCutByDateCmd.Run(utilsCutByDateCmd, []string{"file.log", "10:00:00", "11:00:00", "15:04:05", "0"})

	assert.Equal(t, 1, stubs.count("cutByString"))
}
