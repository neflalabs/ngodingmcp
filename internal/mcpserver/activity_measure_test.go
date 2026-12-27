package mcpserver

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	mayamcpapi "github.com/neflalabs/mayamcp/api"
)

func TestMeasureActivityMatchesMayamcp(t *testing.T) {
	cases := []struct {
		name string
		res  mcp.Result
	}{
		{"nil", nil},
		{"empty", &mcp.CallToolResult{}},
		{"plain text", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "hello world"}}}},
		{"quotes and newlines", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "a\"b\\c\nd\te"}}}},
		{"html chars", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "<tag>&amp;"}}}},
		{"unicode", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "héllo 世界 🚀"}}}},
		{"invalid utf8", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "bad\xffbyte"}}}},
		{"line separators", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "a\u2028b\u2029c"}}}},
		{"control chars", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "\x01\x1f"}}}},
		{"text with meta", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "x", Meta: mcp.Meta{"k": "v"}}}}},
		{"two contents", &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "a"}, &mcp.TextContent{Text: "b"}}}},
		{"structured only", &mcp.CallToolResult{StructuredContent: map[string]any{"a": 1}}},
		{"text and structured", &mcp.CallToolResult{
			Content:           []mcp.Content{&mcp.TextContent{Text: "hello"}},
			StructuredContent: map[string]any{"path": "a.go", "bytes": 12},
		}},
	}
	for _, c := range cases {
		want, wantOK := mayamcpapi.MeasureActivity(c.res)
		got, gotOK := measureActivity(c.res)
		if gotOK != wantOK || got != want {
			t.Errorf("%s: got (%+v, %v), want (%+v, %v)", c.name, got, gotOK, want, wantOK)
		}
	}
}
