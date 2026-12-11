package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Stats is one tick of `GET /containers/{id}/stats?stream=true`, reduced to
// the numbers a log viewer shows next to the log stream: CPU, memory, network
// and block I/O totals plus the process count.
type Stats struct {
	Read       time.Time
	ID         string
	Name       string
	CPUPercent float64
	MemUsage   uint64
	MemLimit   uint64
	MemPercent float64
	NetRx      uint64
	NetTx      uint64
	BlockRead  uint64
	BlockWrite uint64
	PIDs       uint64
}

// statsEnvelope is the daemon's JSON shape (v1 and v2 cgroup accounting).
type statsEnvelope struct {
	Read     time.Time `json:"read"`
	PreCPU   cpuStats  `json:"precpu_stats"`
	CPU      cpuStats  `json:"cpu_stats"`
	Memory   memStats  `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
	Blkio struct {
		IoServiceBytesRecursive []struct {
			Op    string `json:"op"`
			Value uint64 `json:"value"`
		} `json:"io_service_bytes_recursive"`
	} `json:"blkio_stats"`
	PIDs struct {
		Current uint64 `json:"current"`
	} `json:"pids_stats"`
	Name        string `json:"name"`
	ContainerID string `json:"-"`
}

type cpuStats struct {
	Usage struct {
		TotalUsage uint64 `json:"total_usage"`
	} `json:"cpu_usage"`
	SystemUsage uint64   `json:"system_cpu_usage"`
	OnlineCPUs  uint32   `json:"online_cpus"`
	PerCPU      []uint64 `json:"percpu_usage"`
}

type memStats struct {
	Usage uint64            `json:"usage"`
	Limit uint64            `json:"limit"`
	Stats map[string]uint64 `json:"stats"`
}

// decode turns one stats tick into the reduced form. The Docker formula:
// cpu% = (cpu_delta / system_delta) * online_cpus * 100, with the previous
// tick delivered inside the same payload (precpu_stats).
func decodeStats(raw []byte) (Stats, bool) {
	var env statsEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Stats{}, false
	}

	s := Stats{
		Read: env.Read,
		Name: strings.TrimPrefix(env.Name, "/"),
	}

	cpuDelta := float64(0)
	if env.CPU.Usage.TotalUsage >= env.PreCPU.Usage.TotalUsage {
		cpuDelta = float64(env.CPU.Usage.TotalUsage - env.PreCPU.Usage.TotalUsage)
	}
	systemDelta := float64(0)
	if env.CPU.SystemUsage >= env.PreCPU.SystemUsage {
		systemDelta = float64(env.CPU.SystemUsage - env.PreCPU.SystemUsage)
	}
	cpus := float64(env.CPU.OnlineCPUs)
	if cpus == 0 {
		cpus = float64(len(env.CPU.PerCPU))
	}
	if cpus == 0 {
		cpus = 1
	}
	if systemDelta > 0 && cpuDelta > 0 {
		s.CPUPercent = cpuDelta / systemDelta * cpus * 100
	}

	// cgroup v1 reports cache separately; v2 folds reclaimable file pages
	// into inactive_file. Both are subtracted so "usage" matches what the
	// user sees in `docker stats`.
	s.MemUsage = env.Memory.Usage
	if env.Memory.Stats != nil {
		if cache, ok := env.Memory.Stats["cache"]; ok && cache < s.MemUsage {
			s.MemUsage -= cache
		} else if inactive, ok := env.Memory.Stats["inactive_file"]; ok && inactive < s.MemUsage {
			s.MemUsage -= inactive
		}
	}
	s.MemLimit = env.Memory.Limit
	if s.MemLimit > 0 {
		s.MemPercent = float64(s.MemUsage) / float64(s.MemLimit) * 100
	}

	for _, n := range env.Networks {
		s.NetRx += n.RxBytes
		s.NetTx += n.TxBytes
	}
	for _, b := range env.Blkio.IoServiceBytesRecursive {
		switch strings.ToLower(b.Op) {
		case "read":
			s.BlockRead += b.Value
		case "write":
			s.BlockWrite += b.Value
		}
	}
	s.PIDs = env.PIDs.Current

	return s, true
}

// Fields renders the tick as the JSON record produced into the buffer.
func (s Stats) Fields() map[string]any {
	read := s.Read
	if read.IsZero() {
		read = time.Now()
	}
	return map[string]any{
		"metric":      "docker_stats",
		"container":   s.Name,
		"cpu_percent": round2(s.CPUPercent),
		"mem_usage":   s.MemUsage,
		"mem_limit":   s.MemLimit,
		"mem_percent": round2(s.MemPercent),
		"net_rx":      s.NetRx,
		"net_tx":      s.NetTx,
		"block_read":  s.BlockRead,
		"block_write": s.BlockWrite,
		"pids":        s.PIDs,
		"time":        read.UTC().Format(time.RFC3339Nano),
	}
}

// round2 keeps JSON output short (42.129999… → 42.13).
func round2(f float64) float64 {
	return float64(int64(f*100+0.5)) / 100
}

// Stats streams stats ticks for one container until ctx is cancelled or the
// stream ends. Ticks are delivered through the handler; a malformed tick is
// skipped, never fatal.
func (c *Client) Stats(ctx context.Context, ref string, handler func(Stats)) error {
	body, err := c.get(ctx, "/containers/"+ref+"/stats?stream=true")
	if err != nil {
		return err
	}
	defer body.Close()

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if tick, ok := decodeStats([]byte(line)); ok {
			handler(tick)
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("docker stats stream: %w", err)
	}
	return nil
}
