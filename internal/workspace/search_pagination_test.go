package workspace

import "testing"

func TestSearchPaginationAcrossFiles(t *testing.T) {
	ws := newTestWorkspace(t)
	mustWrite(t, ws, "a.txt", "hit1\nx\nhit2\nx\nhit3\n")
	mustWrite(t, ws, "b.txt", "x\nhit4\nhit5\nx\nhit6\n")
	for _, rel := range []string{"", "a.txt", "."} {
		full, err := ws.SearchText(rel, `hit\d`, "", 100)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		offset := 0
		for {
			page, err := ws.SearchTextWithOptions(rel, `hit\d`, "", SearchOptions{Offset: offset, MaxResults: 2, Context: 1})
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range page.Matches {
				got = append(got, m.Text)
				if m.Line > 1 && len(m.Before) != 1 {
					t.Fatalf("%s: before context missing for %+v", rel, m)
				}
				if m.Line < 5 && len(m.After) != 1 {
					t.Fatalf("%s: after context missing for %+v", rel, m)
				}
			}
			if !page.Truncated {
				break
			}
			if page.NextOffset != offset+2 {
				t.Fatalf("%s: next offset = %d, want %d", rel, page.NextOffset, offset+2)
			}
			offset = page.NextOffset
		}
		if rel == "" {
			if len(got) != len(full) {
				t.Fatalf("paged %d matches, full %d", len(got), len(full))
			}
			for i := range full {
				if got[i] != full[i].Text {
					t.Fatalf("match %d = %q, want %q", i, got[i], full[i].Text)
				}
			}
		}
	}
}

func TestSearchPaginationPastEnd(t *testing.T) {
	ws := newTestWorkspace(t)
	mustWrite(t, ws, "a.txt", "hit1\nhit2\n")
	res, err := ws.SearchTextWithOptions("", "hit", "", SearchOptions{Offset: 50, MaxResults: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 0 || res.Truncated || res.NextOffset != 0 {
		t.Fatalf("result = %+v, want empty", res)
	}
}
