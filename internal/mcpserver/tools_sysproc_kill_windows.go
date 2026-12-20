//go:build !unix

package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/procman"
)

type processKillPIDArgs struct {
	PID            int  `json:"pid" jsonschema:"PID to terminate (must have cwd inside active workspace)"`
	Force          bool `json:"force,omitempty" jsonschema:"send SIGKILL immediately instead of SIGTERM"`
	TimeoutSeconds int  `json:"timeout_seconds,omitempty" jsonschema:"grace period before SIGKILL when force=false (default 5)"`
}

type processKillPIDOut struct {
	PID    int    `json:"pid"`
	Signal string `json:"signal"`
	Alive  bool   `json:"alive"`
}

func addProcessKillPID(s *mcp.Server, _ *procman.Manager) {
	addUntypedTool(s, &mcp.Tool{
		Name:        "process_kill_pid",
		Description: "Stop an OS process by PID if its cwd is inside the active workspace (tier: ops).",
		Annotations: destructive(),
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ processKillPIDArgs) (*mcp.CallToolResult, processKillPIDOut, error) {
		return nil, processKillPIDOut{}, fmt.Errorf("process_kill_pid is only supported on Unix/Linux")
	})
}
