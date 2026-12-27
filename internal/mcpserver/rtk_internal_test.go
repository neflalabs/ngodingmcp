package mcpserver

import (
	"os"
	"testing"
	"time"

	"ngodingmcp/internal/config"
	"ngodingmcp/internal/runner"
)

func TestRTKCompactionBypassAndConfig(t *testing.T) {
	orig := GetRTKConfig()
	defer func() {
		SetRTKConfig(orig)
		ResetRTKStats()
	}()

	rawBytes, err := os.ReadFile("testdata/rtk_buntest.txt")
	if err != nil {
		t.Fatal(err)
	}
	raw := string(rawBytes)

	// 1. Default enabled for run_command.
	SetRTKConfig(config.RTKConfig{})
	ResetRTKStats()
	out, did := applyRTKCompaction([]string{"bun", "test"}, raw, false)
	if !did || len(out) >= len(raw) {
		t.Fatalf("expected run_command compaction, got did=%t len=%d raw=%d", did, len(out), len(raw))
	}
	st := GetRTKStats()
	if st.Calls != 1 || st.CompactedCalls != 1 || st.SavedBytes <= 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	// 2. Process compaction respects ApplyToProcess=false.
	outProc, didProc := applyRTKCompaction([]string{"bun", "test"}, raw, true)
	if didProc || outProc != raw {
		t.Fatalf("expected process output unchanged when ApplyToProcess=false, got did=%t", didProc)
	}

	// 3. Process compaction runs when ApplyToProcess=true.
	SetRTKConfig(config.RTKConfig{ApplyToProcess: true})
	outProc2, didProc2 := applyRTKCompaction([]string{"bun", "test"}, raw, true)
	if !didProc2 || len(outProc2) >= len(raw) {
		t.Fatalf("expected process compaction when ApplyToProcess=true, got did=%t", didProc2)
	}

	// 4. Disabled returns raw untouched.
	disabled := false
	SetRTKConfig(config.RTKConfig{Enabled: &disabled})
	outOff, didOff := applyRTKCompaction([]string{"bun", "test"}, raw, false)
	if didOff || outOff != raw {
		t.Fatalf("expected raw output when RTK disabled, got did=%t", didOff)
	}

	// 5. full=true on formatRunResult always bypasses RTK.
	SetRTKConfig(config.RTKConfig{})
	res := runner.Result{Argv: []string{"bun", "test"}, Output: raw, ExitCode: 1}
	formatted := formatRunResult(res, 10*time.Second, true)
	if len(formatted) < len(raw) {
		t.Fatalf("full=true should not compact output: len=%d raw=%d", len(formatted), len(raw))
	}
}
