package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"ngodingmcp/internal/bundle"
	"ngodingmcp/internal/service"
)

func runExportCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	defaultOut := fmt.Sprintf("ngodingmcp-backup-%s.tar.gz", time.Now().UTC().Format("20060102"))
	outPath := fs.String("out", defaultOut, "output .tar.gz bundle path")
	modeStr := fs.String("mode", "", "archive mode: full or portable (schema 2 SQLite snapshot; empty for legacy schema 1)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "error: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	mode := bundle.Mode(strings.ToLower(strings.TrimSpace(*modeStr)))
	if mode != "" && mode != bundle.ModeFull && mode != bundle.ModePortable {
		fmt.Fprintf(stderr, "error: invalid --mode %q (want full or portable)\n", *modeStr)
		return 2
	}
	rep, err := bundle.Export(bundle.ExportOptions{OutPath: *outPath, Mode: mode})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	label := "portable bundle"
	if rep.Schema == bundle.SnapshotSchemaVersion {
		label = fmt.Sprintf("schema %d %s backup", rep.Schema, rep.Mode)
	}
	fmt.Fprintf(stdout, "Exported %s to %s (%d bytes, mode 0600)\n", label, rep.OutPath, rep.Bytes)
	fmt.Fprintf(stdout, "Included files (%d): %s\n", len(rep.Files), strings.Join(rep.Files, ", "))
	if len(rep.Skipped) > 0 {
		fmt.Fprintf(stdout, "Skipped (%d): %s\n", len(rep.Skipped), strings.Join(rep.Skipped, ", "))
	}
	for _, w := range rep.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	fmt.Fprintln(stdout, "Note: bundle contains sensitive credentials (token, adminPasswordHash, OAuth keys, env). Store it safely.")
	return 0
}

func runImportCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dryRun := fs.Bool("dry-run", false, "validate and preview changes without modifying disk")
	yes := fs.Bool("yes", false, "skip confirmation prompt")
	shortY := fs.Bool("y", false, "alias for --yes")
	modeStr := fs.String("mode", string(bundle.ModePortable), "restore mode: portable (default) or full (requires schema 2 full archive)")
	includeEnv := fs.Bool("include-env", true, "restore env file if present in archive")
	newIdentity := fs.Bool("new-identity", false, "skip oauth.json / OAuth tokens (use when cloning to a second live machine)")
	keepAuth := fs.Bool("keep-local-auth", false, "preserve local token, adminPasswordHash, and clientTokens")
	keepNet := fs.Bool("keep-local-network", false, "preserve local addr, publicUrl, and trustedProxies")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: ngodingmcp import [flags] <bundle.tar.gz>")
		return 2
	}
	restoreMode := bundle.Mode(strings.ToLower(strings.TrimSpace(*modeStr)))
	if restoreMode != bundle.ModePortable && restoreMode != bundle.ModeFull {
		fmt.Fprintf(stderr, "error: invalid --mode %q (want portable or full)\n", *modeStr)
		return 2
	}
	archivePath := fs.Arg(0)

	info, err := bundle.Inspect(archivePath)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Bundle: %s (schema %d, mode %s, canFull=%v, created %s, version %s)\n",
		archivePath, info.Manifest.Schema, info.Mode, info.CanFull, info.Manifest.CreatedAt.Format(time.RFC3339), info.Manifest.Version)
	if info.Manifest.Schema == bundle.SnapshotSchemaVersion {
		fmt.Fprintf(stdout, "Snapshot: workspaces=%d apiKeys=%d oauthTokens=%d auditEvents=%d env=%v\n",
			info.Workspaces, info.APIKeys, info.OAuthTokens, info.AuditEvents, info.HasEnv)
	}
	fmt.Fprintf(stdout, "Files (%d): %s\n", len(info.Files), strings.Join(info.Files, ", "))
	if len(info.Skills) > 0 {
		fmt.Fprintf(stdout, "Skills (%d): %s\n", len(info.Skills), strings.Join(info.Skills, ", "))
	}
	for _, w := range info.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	if !*dryRun && !*yes && !*shortY {
		fmt.Fprint(stdout, "WARNING: importing overwrites matching settings/skills (local workspaces are preserved). Continue? [y/N] ")
		line, _ := bufio.NewReader(stdin).ReadString('\n')
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans != "y" && ans != "yes" {
			fmt.Fprintln(stdout, "Import cancelled.")
			return 0
		}
	}

	serverRunning := func() bool {
		mgr, err := service.New()
		if err != nil {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return mgr.Running(ctx)
	}

	rep, err := bundle.Import(bundle.ImportOptions{
		ArchivePath:      archivePath,
		DryRun:           *dryRun,
		Mode:             restoreMode,
		IncludeEnv:       includeEnv,
		NewIdentity:      *newIdentity,
		KeepLocalAuth:    *keepAuth,
		KeepLocalNetwork: *keepNet,
		ServerRunning:    serverRunning,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if rep.DryRun {
		fmt.Fprintf(stdout, "Dry-run OK. Would import (%d): %s\n", len(rep.Imported), strings.Join(rep.Imported, ", "))
		if len(rep.Skipped) > 0 {
			fmt.Fprintf(stdout, "Would skip (%d): %s\n", len(rep.Skipped), strings.Join(rep.Skipped, ", "))
		}
		return 0
	}
	fmt.Fprintf(stdout, "Imported (%d): %s\n", len(rep.Imported), strings.Join(rep.Imported, ", "))
	if len(rep.Skipped) > 0 {
		fmt.Fprintf(stdout, "Skipped (%d): %s\n", len(rep.Skipped), strings.Join(rep.Skipped, ", "))
	}
	if rep.BackupDir != "" {
		fmt.Fprintf(stdout, "Backup saved at: %s\n", rep.BackupDir)
	}
	if rep.BackupDB != "" {
		fmt.Fprintf(stdout, "Pre-restore DB backup saved at: %s\n", rep.BackupDB)
	}
	if rep.RootEmpty {
		fmt.Fprintln(stdout, "Reminder: workspace root is empty. Pass --root <dir> on startup or register workspaces in Web UI.")
	}
	fmt.Fprintln(stdout, "Reminder: run `ngodingmcp -d` to install/refresh the systemd user service on this machine.")
	return 0
}

// Keep os referenced if needed for tests.
var _ = os.ErrNotExist
