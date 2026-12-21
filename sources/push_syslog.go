package sources

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

// Default listen addresses for the push inputs. 514 is privileged; Logdy
// runs unprivileged, so syslog lands on 5514 by default and appliances are
// pointed there (or the address is overridden per descriptor with push_addr).
const (
	// Loopback by default: a push listener is an unauthenticated ingest
	// surface, so exposing it to the network must be an explicit push_addr.
	DefaultSyslogAddr = "127.0.0.1:5514"
	DefaultOTLPAddr   = "127.0.0.1:4318" // the OTLP/HTTP standard port, unprivileged
)

// pushEmitter receives one raw line from a push listener.
type pushEmitter func(line string)

// startPushListener starts the named push protocol on addr and feeds every
// received record to emit until ctx is cancelled. It reports the address it
// actually bound (":0" picks a free port).
func startPushListener(ctx context.Context, protocol, addr string, emit pushEmitter) (string, error) {
	switch protocol {
	case "syslog":
		return startSyslogListener(ctx, addr, emit)
	case "otlp":
		return startOTLPListener(ctx, addr, emit)
	default:
		return "", fmt.Errorf("unknown push protocol %q", protocol)
	}
}

// startSyslogListener serves RFC 5424 / RFC 3164 syslog over UDP and TCP
// until ctx is done. Each datagram and each TCP line is one record; the
// source's syslog parser splits priority, timestamp, host and tag later.
func startSyslogListener(ctx context.Context, addr string, emit pushEmitter) (string, error) {
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return "", err
	}
	udp, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return "", fmt.Errorf("syslog udp listen on %s: %w", addr, err)
	}

	tcp, err := net.Listen("tcp", udp.LocalAddr().String())
	if err != nil {
		udp.Close()
		return "", fmt.Errorf("syslog tcp listen on %s: %w", addr, err)
	}

	bound := udp.LocalAddr().String()
	utils.Logger.WithFields(logrus.Fields{"addr": bound}).Info("Listening for syslog (UDP+TCP)")

	var wg sync.WaitGroup
	wg.Add(3)

	go func() {
		defer wg.Done()
		<-ctx.Done()
		udp.Close()
		tcp.Close()
	}()

	// UDP: one datagram per record, newline-separated records tolerated.
	go func() {
		defer wg.Done()
		buf := make([]byte, 64*1024)
		for {
			n, _, err := udp.ReadFromUDP(buf)
			if err != nil {
				if ctx.Err() != nil || isClosedConnErr(err) {
					return
				}
				utils.Logger.WithFields(logrus.Fields{"error": err.Error()}).Debug("syslog udp read failed")
				continue
			}
			for _, line := range strings.Split(string(buf[:n]), "\n") {
				line = strings.TrimRight(line, "\r")
				if line != "" {
					emit(line)
				}
			}
		}
	}()

	// TCP: newline-framed records.
	go func() {
		defer wg.Done()
		for {
			conn, err := tcp.Accept()
			if err != nil {
				if ctx.Err() != nil || isClosedConnErr(err) {
					return
				}
				utils.Logger.WithFields(logrus.Fields{"error": err.Error()}).Debug("syslog tcp accept failed")
				continue
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				scanner := bufio.NewScanner(c)
				scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
				for scanner.Scan() {
					line := strings.TrimRight(scanner.Text(), "\r")
					if line != "" {
						emit(line)
					}
				}
			}(conn)
		}
	}()

	go func() {
		wg.Wait()
		utils.Logger.WithFields(logrus.Fields{"addr": bound}).Info("Syslog listener stopped")
	}()

	return bound, nil
}

// isClosedConnErr reports whether err is the expected consequence of closing
// a listener on shutdown.
func isClosedConnErr(err error) bool {
	return err != nil && errors.Is(err, net.ErrClosed)
}
