//go:build !unix

package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ngodingmcp/internal/procman"
)

func runProcessKillPID(_ context.Context, _ *procman.Manager, _ int, _ bool, _ int) (*mcp.CallToolResult, any, error) {
	return nil, nil, fmt.Errorf("sysproc action=kill_pid is only supported on Unix/Linux")
}
