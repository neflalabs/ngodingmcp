package procman

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestLogBufferManyLinesCompacts(t *testing.T) {
	b := newLogBuffer(4096)
	for i := 1; i <= 20000; i++ {
		if _, err := b.Write([]byte(fmt.Sprintf("line-%05d\n", i))); err != nil {
			t.Fatal(err)
		}
		if b.start > 1024 && b.start*2 >= len(b.lines) {
			t.Fatalf("line %d: uncompacted start=%d len=%d", i, b.start, len(b.lines))
		}
	}
	if b.Len() > 4096 {
		t.Fatalf("Len = %d, want <= 4096", b.Len())
	}
	if !b.Dropped() {
		t.Fatal("Dropped = false, want true")
	}
	res := b.Read(0, 0)
	if res.NextSeq != 20000 {
		t.Fatalf("NextSeq = %d, want 20000", res.NextSeq)
	}
	if len(res.Lines) == 0 {
		t.Fatal("no retained lines")
	}
	total := 0
	for i, line := range res.Lines {
		if i > 0 && line.Seq != res.Lines[i-1].Seq+1 {
			t.Fatalf("non-contiguous seq at %d: %d after %d", i, line.Seq, res.Lines[i-1].Seq)
		}
		total += len(line.Text) + 1
	}
	if total > 4096 {
		t.Fatalf("retained bytes = %d, want <= 4096", total)
	}
	first := res.Lines[0].Seq
	if got := res.Lines[len(res.Lines)-1].Text; got != "line-20000" {
		t.Fatalf("last line = %q, want line-20000", got)
	}
	if !strings.Contains(b.Text(), "line-20000") {
		t.Fatal("Text missing latest line")
	}
	if got := b.Read(0, first-2); !got.Truncated {
		t.Fatal("expected truncated cursor before retained range")
	}
	if got := b.Read(0, first-1); got.Truncated {
		t.Fatal("cursor at retained start must not be truncated")
	}
	if !b.Match(regexp.MustCompile(`line-20000`)) {
		t.Fatal("Match missed latest line")
	}
}
