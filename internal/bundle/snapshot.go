package bundle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"archive/tar"
	"compress/gzip"

	"ngodingmcp/internal/buildinfo"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/store"
)

func exportSnapshotV2(opts ExportOptions) (ExportReport, error) {
	if opts.Mode != ModeFull && opts.Mode != ModePortable {
		return ExportReport{}, fmt.Errorf("invalid backup mode %q (want %q or %q)", opts.Mode, ModeFull, ModePortable)
	}
	cfgDir, err := resolveConfigDir(opts.ConfigDir)
	if err != nil {
		return ExportReport{}, err
	}
	if strings.TrimSpace(opts.OutPath) == "" {
		return ExportReport{}, errors.New("export output path is required")
	}

	st := opts.Store
	if st == nil {
		dbPath := bundleDBPath(cfgDir)
		if dbPath == "" {
			return ExportReport{}, errors.New("SQLite database path could not be resolved")
		}
		if _, err := os.Stat(dbPath); err != nil {
			return ExportReport{}, fmt.Errorf("SQLite store unavailable at %s: %w", dbPath, err)
		}
		opened, err := store.Open(dbPath)
		if err != nil {
			return ExportReport{}, fmt.Errorf("open SQLite store: %w", err)
		}
		defer opened.Close()
		st = opened
	}

	tmpDir, err := os.MkdirTemp("", "ngodingmcp-snap-*")
	if err != nil {
		return ExportReport{}, fmt.Errorf("create snapshot temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	snapPath := filepath.Join(tmpDir, SnapshotDBFile)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if opts.Mode == ModePortable {
		err = st.ExportPortableCopy(ctx, snapPath)
	} else {
		err = st.BackupTo(ctx, snapPath)
	}
	if err != nil {
		return ExportReport{}, fmt.Errorf("snapshot database: %w", err)
	}
	dbBytes, err := os.ReadFile(snapPath)
	if err != nil {
		return ExportReport{}, fmt.Errorf("read snapshot database: %w", err)
	}

	var entries []archiveEntry
	var skipped []string
	var warnings []string

	entries = append(entries, archiveEntry{name: SnapshotDBFile, data: dbBytes, mode: 0o600})

	// Optional env file (filtered in portable mode, kept verbatim in full mode).
	envData, err := os.ReadFile(filepath.Join(cfgDir, "env"))
	if err == nil {
		if opts.Mode == ModePortable {
			filtered, envSkipped, envWarnings := config.FilterPortableEnv(string(envData))
			skipped = append(skipped, envSkipped...)
			warnings = append(warnings, envWarnings...)
			envData = []byte(filtered)
		}
		entries = append(entries, archiveEntry{name: "env", data: envData, mode: 0o600})
	} else if !errors.Is(err, os.ErrNotExist) {
		return ExportReport{}, fmt.Errorf("read env: %w", err)
	}

	// Optional skills/ directory (regular files only; skip symlinks).
	skillsRoot := filepath.Join(cfgDir, "skills")
	if info, statErr := os.Stat(skillsRoot); statErr == nil && info.IsDir() {
		err = filepath.WalkDir(skillsRoot, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if p == skillsRoot {
				return nil
			}
			rel, err := filepath.Rel(skillsRoot, p)
			if err != nil {
				return err
			}
			arcName := "skills/" + filepath.ToSlash(rel)
			if d.Type()&os.ModeSymlink != 0 {
				skipped = append(skipped, arcName+" (symlink)")
				return nil
			}
			if d.IsDir() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if !fi.Mode().IsRegular() {
				skipped = append(skipped, arcName+" (non-regular)")
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			mode := int64(0o600)
			if fi.Mode().Perm()&0o111 != 0 {
				mode = 0o700
			}
			entries = append(entries, archiveEntry{name: arcName, data: data, mode: mode})
			return nil
		})
		if err != nil {
			return ExportReport{}, fmt.Errorf("walk skills: %w", err)
		}
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
	sort.Strings(skipped)

	filesMap := make(map[string]string, len(entries))
	fileNames := make([]string, 0, len(entries))
	for _, e := range entries {
		filesMap[e.name] = sha256Hex(e.data)
		fileNames = append(fileNames, e.name)
	}
	manifest := Manifest{
		Schema:    SnapshotSchemaVersion,
		Mode:      opts.Mode,
		CreatedAt: time.Now().UTC(),
		Version:   buildinfo.Version(),
		Files:     filesMap,
		Skipped:   skipped,
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return ExportReport{}, fmt.Errorf("marshal manifest: %w", err)
	}
	manifestJSON = append(manifestJSON, '\n')

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	writeEntry := func(name string, data []byte, mode int64) error {
		hdr := &tar.Header{
			Name:    name,
			Mode:    mode,
			Size:    int64(len(data)),
			ModTime: manifest.CreatedAt,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := writeEntry(ManifestFile, manifestJSON, 0o600); err != nil {
		return ExportReport{}, fmt.Errorf("write manifest: %w", err)
	}
	for _, e := range entries {
		if err := writeEntry(e.name, e.data, e.mode); err != nil {
			return ExportReport{}, fmt.Errorf("write %s: %w", e.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return ExportReport{}, fmt.Errorf("close tar: %w", err)
	}
	if err := gw.Close(); err != nil {
		return ExportReport{}, fmt.Errorf("close gzip: %w", err)
	}

	outDir := filepath.Dir(opts.OutPath)
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return ExportReport{}, fmt.Errorf("create export dir: %w", err)
	}
	tmp, err := os.CreateTemp(outDir, ".ngodingmcp-bundle-*.tmp")
	if err != nil {
		return ExportReport{}, fmt.Errorf("create temp bundle: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return ExportReport{}, err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		cleanup()
		return ExportReport{}, err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return ExportReport{}, err
	}
	if err := os.Rename(tmpName, opts.OutPath); err != nil {
		cleanup()
		return ExportReport{}, fmt.Errorf("finalize bundle: %w", err)
	}

	return ExportReport{
		OutPath:  opts.OutPath,
		Schema:   SnapshotSchemaVersion,
		Mode:     opts.Mode,
		Files:    fileNames,
		Skipped:  skipped,
		Warnings: warnings,
		Bytes:    int64(buf.Len()),
	}, nil
}

func inspectSnapshotDB(dbBytes []byte) (store.SnapshotCounts, error) {
	tmpDir, err := os.MkdirTemp("", "ngodingmcp-inspect-*")
	if err != nil {
		return store.SnapshotCounts{}, err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	tmpDB := filepath.Join(tmpDir, SnapshotDBFile)
	if err := os.WriteFile(tmpDB, dbBytes, 0o600); err != nil {
		return store.SnapshotCounts{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := store.IntegrityCheck(ctx, tmpDB); err != nil {
		return store.SnapshotCounts{}, fmt.Errorf("%w: %v", ErrInvalidBundle, err)
	}
	return store.ReadSnapshotCounts(ctx, tmpDB)
}

func importSnapshotV2(opts ImportOptions, cfgDir string, manifest Manifest, entries map[string]archiveEntry) (ImportReport, error) {
	targetMode := opts.Mode
	if targetMode == "" {
		targetMode = ModePortable
	}
	if targetMode != ModeFull && targetMode != ModePortable {
		return ImportReport{}, fmt.Errorf("invalid restore mode %q (want %q or %q)", targetMode, ModeFull, ModePortable)
	}
	if targetMode == ModeFull && manifest.Mode != ModeFull {
		return ImportReport{}, fmt.Errorf("%w: cannot perform full restore from a %s archive", ErrInvalidBundle, manifest.Mode)
	}
	includeEnv := true
	if opts.IncludeEnv != nil {
		includeEnv = *opts.IncludeEnv
	}

	tmpDir, err := os.MkdirTemp("", "ngodingmcp-restore-*")
	if err != nil {
		return ImportReport{}, err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	srcDBPath := filepath.Join(tmpDir, SnapshotDBFile)
	if err := os.WriteFile(srcDBPath, entries[SnapshotDBFile].data, 0o600); err != nil {
		return ImportReport{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := store.IntegrityCheck(ctx, srcDBPath); err != nil {
		return ImportReport{}, fmt.Errorf("%w: %v", ErrInvalidBundle, err)
	}

	var imported []string
	var skipped []string
	var warnings []string
	var skillsChanged []string
	rep := ImportReport{DryRun: opts.DryRun, Mode: targetMode}

	if opts.DryRun {
		imported = append(imported, SnapshotDBFile+" ("+string(targetMode)+")")
		if _, ok := entries["env"]; ok {
			if includeEnv {
				imported = append(imported, "env")
			} else {
				skipped = append(skipped, "env (excluded)")
			}
		}
		for name := range entries {
			if strings.HasPrefix(name, "skills/") {
				imported = append(imported, name)
			}
		}
		sort.Strings(imported)
		sort.Strings(skipped)
		rep.Imported = imported
		rep.Skipped = skipped
		return rep, nil
	}

	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return ImportReport{}, err
	}
	destDBPath := filepath.Join(cfgDir, store.DefaultDBFile)

	if targetMode == ModeFull {
		if _, err := os.Stat(destDBPath); err == nil {
			backupPath := destDBPath + ".pre-restore"
			curData, err := os.ReadFile(destDBPath)
			if err != nil {
				return ImportReport{}, fmt.Errorf("backup existing db: %w", err)
			}
			if err := os.WriteFile(backupPath, curData, 0o600); err != nil {
				return ImportReport{}, fmt.Errorf("write pre-restore backup: %w", err)
			}
			rep.BackupDB = backupPath
		}
		stagePath := destDBPath + ".restore.tmp"
		if err := os.WriteFile(stagePath, entries[SnapshotDBFile].data, 0o600); err != nil {
			return ImportReport{}, fmt.Errorf("stage restored db: %w", err)
		}
		if err := os.Rename(stagePath, destDBPath); err != nil {
			_ = os.Remove(stagePath)
			return ImportReport{}, fmt.Errorf("swap restored db: %w", err)
		}
		imported = append(imported, SnapshotDBFile)
	} else {
		// Portable / config-only restore from either a full or portable schema 2 snapshot.
		srcStore, err := store.Open(srcDBPath)
		if err != nil {
			return ImportReport{}, fmt.Errorf("open archive db: %w", err)
		}
		defer srcStore.Close()

		cfgRec, hasCfg, err := srcStore.GetSetting(ctx, bundleConfigSettingKey)
		if err != nil {
			return ImportReport{}, fmt.Errorf("read archive config: %w", err)
		}
		var mergedCfg config.Config
		if hasCfg && strings.TrimSpace(cfgRec.ValueJSON) != "" {
			if err := json.Unmarshal([]byte(cfgRec.ValueJSON), &mergedCfg); err != nil {
				return ImportReport{}, fmt.Errorf("%w: parse archive config: %v", ErrInvalidBundle, err)
			}
		}
		mergedCfg = config.StripWorkspaces(mergedCfg)

		// Preserve local workspace bindings and optional auth/network fields.
		if localCfg, ok, lerr := loadConfigFromStore(cfgDir); lerr == nil && ok {
			mergedCfg.Root = localCfg.Root
			mergedCfg.Workspaces = localCfg.Workspaces
			mergedCfg.WorkspaceRoots = localCfg.WorkspaceRoots
			if opts.KeepLocalAuth {
				mergedCfg.Token = localCfg.Token
				mergedCfg.AdminPasswordHash = localCfg.AdminPasswordHash
				mergedCfg.ClientTokens = localCfg.ClientTokens
				skipped = append(skipped, "config:auth (--keep-local-auth)")
			}
			if opts.KeepLocalNetwork {
				mergedCfg.Addr = localCfg.Addr
				mergedCfg.PublicURL = localCfg.PublicURL
				mergedCfg.TrustedProxies = localCfg.TrustedProxies
				skipped = append(skipped, "config:network (--keep-local-network)")
			}
		}
		rep.RootEmpty = strings.TrimSpace(mergedCfg.Root) == "" && len(mergedCfg.WorkspaceRoots) == 0 && len(mergedCfg.Workspaces) == 0

		apiKeys, err := srcStore.ListAPIKeys(ctx)
		if err != nil {
			return ImportReport{}, fmt.Errorf("read archive api_keys: %w", err)
		}
		replaceKeys := !opts.KeepLocalAuth
		if !replaceKeys {
			apiKeys = nil
			skipped = append(skipped, "api_keys (--keep-local-auth)")
		}

		replaceOAuth := !opts.NewIdentity
		var oauthLive []store.OAuthRefreshTokenRecord
		var oauthCons []store.OAuthConsumedTokenRecord
		if replaceOAuth {
			oauthLive, oauthCons, err = srcStore.LoadOAuthTokens(ctx, time.Now().UTC())
			if err != nil {
				return ImportReport{}, fmt.Errorf("read archive oauth tokens: %w", err)
			}
		} else {
			skipped = append(skipped, "oauth_tokens (--new-identity)")
		}

		if err := syncBundleToStore(cfgDir, mergedCfg, replaceKeys, apiKeys, replaceOAuth, oauthLive, oauthCons); err != nil {
			return ImportReport{}, fmt.Errorf("sync portable bundle to store: %w", err)
		}
		imported = append(imported, "config")
		if replaceKeys {
			imported = append(imported, "api_keys")
		}
		if replaceOAuth {
			imported = append(imported, "oauth_tokens")
		}
	}

	if envEntry, ok := entries["env"]; ok {
		if !includeEnv {
			skipped = append(skipped, "env (excluded)")
		} else {
			envText := string(envEntry.data)
			if targetMode == ModePortable {
				filtered, envSkipped, envWarnings := config.FilterPortableEnv(envText)
				skipped = append(skipped, envSkipped...)
				warnings = append(warnings, envWarnings...)
				envText = filtered
				if opts.KeepLocalAuth {
					for _, k := range []string{"NGODINGMCP_TOKEN", "NGODINGMCP_ADMIN_PASSWORD_HASH"} {
						envText, skipped = stripEnvKey(envText, k, skipped)
					}
				}
			}
			envPath := filepath.Join(cfgDir, "env")
			if err := os.WriteFile(envPath, []byte(envText), 0o600); err != nil {
				return ImportReport{}, fmt.Errorf("write env: %w", err)
			}
			imported = append(imported, "env")
		}
	}

	for name, e := range entries {
		if !strings.HasPrefix(name, "skills/") {
			continue
		}
		rel := strings.TrimPrefix(name, "skills/")
		dst := filepath.Join(cfgDir, "skills", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return ImportReport{}, fmt.Errorf("mkdir skill %s: %w", rel, err)
		}
		perm := os.FileMode(0o600)
		if e.mode&0o111 != 0 {
			perm = 0o700
		}
		if err := os.WriteFile(dst, e.data, perm); err != nil {
			return ImportReport{}, fmt.Errorf("write skill %s: %w", rel, err)
		}
		imported = append(imported, name)
		skillsChanged = append(skillsChanged, name)
	}

	sort.Strings(imported)
	sort.Strings(skipped)
	sort.Strings(skillsChanged)
	rep.Imported = imported
	rep.Skipped = skipped
	rep.Warnings = warnings
	rep.SkillsChanged = skillsChanged
	return rep, nil
}
