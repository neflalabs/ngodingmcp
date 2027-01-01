package app

import (
	"os"
	"path/filepath"
	"testing"

	"ngodingmcp/internal/config"
)

func closeTestCore(t *testing.T, core *Core) {
	t.Helper()
	t.Cleanup(func() {
		if core.LogBuffer != nil {
			core.LogBuffer.Close()
		}
		if core.Store != nil {
			config.SetBackend(nil)
			_ = core.Store.Close()
		}
	})
}

func TestNewCoreBuildsRuntimeWithoutFrontEnd(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	core, err := NewCore(Config{Root: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatalf("NewCore: %v", err)
	}
	closeTestCore(t, core)
	if core.Workspace == nil || core.MCPServer == nil {
		t.Fatal("core without workspace or MCP server")
	}
	if core.Logger == nil {
		t.Fatal("core without logger")
	}
	if core.Restarter == nil {
		t.Fatal("core without restarter")
	}
	if core.Runner != nil || core.Processes != nil || core.Downloader != nil {
		t.Fatal("opt-in helpers should be off by default")
	}
	if core.ToolCount <= 0 {
		t.Fatalf("ToolCount = %d, want > 0", core.ToolCount)
	}
}

func TestNewCoreEnablesOptInHelpers(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	core, err := NewCore(Config{
		Root:          t.TempDir(),
		Version:       "test",
		AllowRun:      true,
		AllowDownload: true,
	})
	if err != nil {
		t.Fatalf("NewCore: %v", err)
	}
	closeTestCore(t, core)
	if core.Runner == nil || core.Processes == nil {
		t.Fatal("run helpers missing")
	}
	if core.Downloader == nil {
		t.Fatal("downloader missing")
	}
	if core.Restarter == nil {
		t.Fatal("restarter missing")
	}
}

func TestNewCoreWiresSkillsDirIntoRunner(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)

	scriptsDir := filepath.Join(cfgHome, "ngodingmcp", "skills", "taskdev", "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgHome, "ngodingmcp", "skills", "taskdev", "SKILL.md"), []byte("---\nname: taskdev\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(scriptsDir, "taskdev_cli.py")
	if err := os.WriteFile(script, []byte("print('ok')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	core, err := NewCore(Config{
		Root:     t.TempDir(),
		Version:  "test",
		AllowRun: true,
	})
	if err != nil {
		t.Fatalf("NewCore: %v", err)
	}
	closeTestCore(t, core)
	if err := core.Runner.Check([]string{"python3", script, "validate", "--root", "TaskDev"}); err != nil {
		t.Fatalf("expected trusted skill script allowed, got %v", err)
	}
	// Switching workspace root must preserve SkillsDir trust.
	core.Runner.SetRoot(t.TempDir())
	if err := core.Runner.Check([]string{"python3", script, "next", "--json"}); err != nil {
		t.Fatalf("expected trusted skill script allowed after SetRoot, got %v", err)
	}
}
