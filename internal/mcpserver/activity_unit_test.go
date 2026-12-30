package mcpserver

import (
	"encoding/json"
	"testing"
)

func TestJSONValueBytesMatchesMarshal(t *testing.T) {
	cases := []any{
		map[string]any{"ok": true, "items": []int{1, 2, 3}, "text": "hello <world> & \"quotes\""},
		struct {
			Name  string `json:"name"`
			Count int    `json:"count"`
		}{Name: "ngoding", Count: 42},
		json.RawMessage(`{"raw":true}`),
		[]byte(`{"bytes":123}`),
		"simple string",
	}
	for i, tc := range cases {
		var want int64
		switch b := tc.(type) {
		case json.RawMessage:
			want = int64(len(b))
		case []byte:
			want = int64(len(b))
		default:
			raw, err := json.Marshal(tc)
			if err != nil {
				t.Fatalf("case %d marshal: %v", i, err)
			}
			want = int64(len(raw))
		}
		if got := jsonValueBytes(tc); got != want {
			t.Errorf("case %d: jsonValueBytes = %d, want %d", i, got, want)
		}
	}
}
