package updater

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPreflightVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell script")
	}

	cases := []struct {
		name    string
		output  string
		wantTag string
		wantErr bool
	}{
		{
			name:    "exact tag",
			output:  "ngodingmcp v2026.12.60\n",
			wantTag: "v2026.12.60",
			wantErr: false,
		},
		{
			name:    "tag with commit metadata",
			output:  "ngodingmcp v2026.12.60+c3d1520\n",
			wantTag: "v2026.12.60",
			wantErr: false,
		},
		{
			name:    "tag with dev metadata",
			output:  "ngodingmcp v2026.12.60+dev\n",
			wantTag: "v2026.12.60",
			wantErr: false,
		},
		{
			name:    "prefix collision rejected",
			output:  "ngodingmcp v2026.1.10\n",
			wantTag: "v2026.1.1",
			wantErr: true,
		},
		{
			name:    "prefix collision with commit metadata rejected",
			output:  "ngodingmcp v2026.1.10+c3d1520\n",
			wantTag: "v2026.1.1",
			wantErr: true,
		},
		{
			name:    "wrong binary prefix rejected",
			output:  "otherapp v2026.12.60+c3d1520\n",
			wantTag: "v2026.12.60",
			wantErr: true,
		},
		{
			name:    "missing version token rejected",
			output:  "ngodingmcp\n",
			wantTag: "v2026.12.60",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "fake-ngodingmcp")
			script := "#!/bin/sh\nprintf '%s' '" + tc.output + "'\n"
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatalf("write fake binary: %v", err)
			}
			err := PreflightVersion(context.Background(), bin, tc.wantTag)
			if tc.wantErr && err == nil {
				t.Fatalf("PreflightVersion(%q, %q) = nil, want error", tc.output, tc.wantTag)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("PreflightVersion(%q, %q) = %v, want nil", tc.output, tc.wantTag, err)
			}
		})
	}
}
