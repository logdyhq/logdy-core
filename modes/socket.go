package modes

import (
	"bufio"
	"net"
	"os"

	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

func handleConnection(conn net.Conn, ch chan models.Message, port string) {
	defer conn.Close()

	// Create a new bufio.Scanner to read lines from the connection
	scanner := bufio.NewScanner(conn)

	// Read lines from the connection and write them to the channel
	for scanner.Scan() {
		ProduceMessageString(ch, scanner.Text(), models.MessageTypeStdout, &models.MessageOrigin{Port: port, File: ""})
	}
}

func StartSocketServers(ch chan models.Message, ip string, ports []string) {
	for _, port := range ports {
		go func(port string) {
			if err := startSocketServer(ch, ip, port); err != nil {
				utils.Logger.Error("Error starting server:", err)
				os.Exit(1)
			}
		}(port)
	}
}

// startSocketServer listens on ip:port and serves until the listener closes. It
// returns the bind error instead of exiting so callers (and tests) decide what to
// do with it.
func startSocketServer(ch chan models.Message, ip string, port string) error {
	addr := ip + ":" + port

	server, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}

	utils.Logger.WithFields(logrus.Fields{
		"address": addr,
	}).Info("TCP Server is listening")

	serveSocketConnections(ch, server, port)

	return nil
}

// serveSocketConnections accepts connections until the listener is closed. It is
// separate from startSocketServer so tests can bind an ephemeral port instead of
// relying on a fixed one (and so a closed listener ends the loop instead of
// spinning on the error).
func serveSocketConnections(ch chan models.Message, server net.Listener, port string) {
	defer server.Close()

	for {
		conn, err := server.Accept()
		if err != nil {
			return
		}

		utils.Logger.Info("Connection accepted")
		go handleConnection(conn, ch, port)
	}
}
