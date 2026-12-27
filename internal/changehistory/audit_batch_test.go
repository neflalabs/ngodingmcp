package changehistory

import "testing"

func TestInMemorySnapshotEvictionKeepsNewSnapshot(t *testing.T) {
	b, err := New(Options{Capacity: 2})
	if err != nil {
		t.Fatal(err)
	}
	b.RecordWithSnapshot(Change{Op: "edit", Path: "a.txt"}, []byte("v1"))
	b.RecordWithSnapshot(Change{Op: "edit", Path: "b.txt"}, []byte("v2"))
	c3 := b.RecordWithSnapshot(Change{Op: "edit", Path: "c.txt"}, []byte("v3"))
	if !c3.HasSnapshot {
		t.Fatal("c3.HasSnapshot = false, want true")
	}
	got, ok := b.LoadSnapshot(c3.ID)
	if !ok || string(got) != "v3" {
		t.Fatalf("LoadSnapshot(%s) = (%q, %v), want (\"v3\", true)", c3.ID, got, ok)
	}
}
