package procman

import (
	"strings"
	"testing"
)

func BenchmarkLogBufferAddLines(b *testing.B) {
	line := []byte(strings.Repeat("x", 80) + "\n")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf := newLogBuffer(256 << 10)
		for j := 0; j < 50_000; j++ {
			_, _ = buf.Write(line)
		}
	}
}
