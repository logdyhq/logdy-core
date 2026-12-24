package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	logdyhttp "github.com/logdyhq/logdy-core/http"
	"github.com/spf13/cobra"
)

// mcpCmd is an MCP server over stdio: the tools are the running Logdy's API
// operations (the same table the HTTP server and the OpenAPI document are
// built from), and a tool call becomes an HTTP request to that process.
var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "MCP server (stdio) over a running Logdy: the API's operations as tools for an agent",
	Long: `Runs a Model Context Protocol server over stdin/stdout. Its tools are the
operations of the Logdy instance given with --url: the read API (records,
facets, histogram, signatures, meta, scan status), the buffer, the sources
panel, the docker picker, the layout, the export and the ingest — the same
operations GET /api/openapi.json describes.

The tools' input schemas come from that document, so the API and the tools
cannot disagree.

Configuration (flags or environment):
  --url         the Logdy instance (LOGDY_URL, default http://127.0.0.1:8080)
  --password    the UI password (LOGDY_UI_PASS), when the instance has one
  --api-key     the API key (LOGDY_API_KEY), for the read API and the ingest

Example MCP client entry:
  logdy mcp --url http://127.0.0.1:8080 --password "$LOGDY_UI_PASS"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runMCPServer(cmd, os.Stdin, os.Stdout)
	},
}

// runMCPServer is the stdio loop: newline-delimited JSON-RPC in, answers out.
func runMCPServer(cmd *cobra.Command, in io.Reader, out io.Writer) error {
	base, _ := cmd.Flags().GetString("url")
	if base == "" {
		base = os.Getenv("LOGDY_URL")
	}
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	base = strings.TrimSuffix(base, "/")

	password, _ := cmd.Flags().GetString("password")
	if password == "" {
		password = os.Getenv("LOGDY_UI_PASS")
	}
	apiKey, _ := cmd.Flags().GetString("api-key")
	if apiKey == "" {
		apiKey = os.Getenv("LOGDY_API_KEY")
	}
	apiPrefix, _ := cmd.Flags().GetString("api-prefix")
	apiPrefix = strings.TrimSuffix(apiPrefix, "/")

	bearer := apiKey
	if bearer == "" {
		bearer = password
	}

	tools := logdyhttp.MCPTools()
	client := &http.Client{Timeout: 120 * time.Second}

	call := func(op logdyhttp.APIOperation, query url.Values, body []byte) (int, []byte) {
		target := base + apiPrefix + op.Path
		if len(query) > 0 {
			target += "?" + query.Encode()
		}

		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequest(op.Method, target, reader)
		if err != nil {
			return http.StatusInternalServerError, []byte(`{"error":` + mustJSON(err.Error()) + `}`)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}

		resp, err := client.Do(req)
		if err != nil {
			return http.StatusBadGateway, []byte(`{"error":` + mustJSON("logdy at "+base+" did not answer: "+err.Error()) + `}`)
		}
		defer resp.Body.Close()

		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return http.StatusBadGateway, []byte(`{"error":` + mustJSON(err.Error()) + `}`)
		}

		return resp.StatusCode, raw
	}

	scanner := bufio.NewReaderSize(in, 1<<20)
	for {
		line, err := scanner.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			answer := logdyhttp.MCPHandleMessage(trimmed, tools, call)
			if answer != nil {
				if _, werr := out.Write(append(answer, '\n')); werr != nil {
					return werr
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}

			return err
		}
	}
}

// mustJSON quotes a string for an error body.
func mustJSON(s string) string {
	out, err := json.Marshal(s)
	if err != nil {
		return fmt.Sprintf("%q", s)
	}

	return string(out)
}

func init() {
	mcpCmd.Flags().StringP("url", "", "", "The Logdy instance to talk to (env: LOGDY_URL, default http://127.0.0.1:8080)")
	mcpCmd.Flags().StringP("password", "", "", "The UI password of that instance (env: LOGDY_UI_PASS)")
	mcpCmd.Flags().StringP("api-key", "", "", "The API key of that instance (env: LOGDY_API_KEY)")
	mcpCmd.Flags().StringP("api-prefix", "", "", "The UI path prefix of that instance (--ui-path), when it has one")
	rootCmd.AddCommand(mcpCmd)
}
