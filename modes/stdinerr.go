package modes

import (
	"io"
	"os/exec"

	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
)

func readOutput(reader io.Reader, outputCh chan models.Message, messageType models.LogType) {
	// ReadLines, not a scanner: a command's long log line is one line.
	_ = ReadLines(reader, func(line string) {
		ProduceMessageString(outputCh, line, messageType, nil)
	})
}

func StartCmd(ch chan models.Message, cmdStr string, args []string) {
	startCmd(exec.Command(cmdStr, args...), ch)
}

// startCmd wires an already built command to the channel. Separate from StartCmd
// so the failure paths (unusable pipes, a command that will not start) can be
// exercised without spawning a process.
func startCmd(cmd *exec.Cmd, ch chan models.Message) {
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		utils.Logger.Error("Error creating stdout pipe:", err)
		return
	}

	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		utils.Logger.Error("Error creating stderr pipe:", err)
		return
	}

	if err := cmd.Start(); err != nil {
		utils.Logger.Error("Error starting command:", err)
		return
	}
	go readOutput(stdoutPipe, ch, models.MessageTypeStdout)
	go readOutput(stderrPipe, ch, models.MessageTypeStderr)
	utils.Logger.Info("Listening to stdout/stderr")
}
