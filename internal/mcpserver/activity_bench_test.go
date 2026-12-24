package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
)

func BenchmarkActivityHeavyArgs(b *testing.B) {
	raw, err := json.Marshal(map[string]any{
		"path":    "internal/app/app.go",
		"content": strings.Repeat("x", 1_900_000),
		"offset":  0,
		"limit":   100,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Run("target", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = activityTarget(raw)
		}
	})
	b.Run("summary", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			a := parseActivityArgs(raw)
			_ = a.summary()
		}
	})
}

func BenchmarkExtractWorkspaceArgHeavy(b *testing.B) {
	raw, err := json.Marshal(map[string]any{
		"path":    "internal/app/app.go",
		"content": strings.Repeat("x", 1_900_000),
	})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = extractWorkspaceArg(raw)
	}
}
