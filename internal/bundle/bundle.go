// Package bundle exports and imports portable NgodingMCP configuration
// archives (tar.gz, schema 1) without machine-bound workspace paths or runtime
// state. It uses only the Go standard library.
package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/buildinfo"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/oauth"
	"ngodingmcp/internal/store"
)

const (
	// SchemaVersion is the legacy JSON bundle manifest schema (1).
	SchemaVersion = 1
	// SnapshotSchemaVersion is the unified SQLite-snapshot bundle manifest schema (2).
	SnapshotSchemaVersion = 2
	// ManifestFile is the metadata file inside the archive.
	ManifestFile = "manifest.json"
	// PortableConfigFile is the workspace-stripped config.json inside schema 1 archives.
	PortableConfigFile = "config.portable.json"
	// SnapshotDBFile is the SQLite snapshot filename inside schema 2 archives.
	SnapshotDBFile = store.DefaultDBFile

	// MaxFileBytes bounds any single non-DB file extracted from an untrusted bundle.
	MaxFileBytes = 8 << 20 // 8 MiB
	// MaxDBFileBytes bounds the ngodingmcp.db SQLite snapshot inside a schema 2 archive.
	MaxDBFileBytes = 256 << 20 // 256 MiB
	// MaxTotalBytes bounds total uncompressed bytes extracted from a bundle.
	MaxTotalBytes = 320 << 20 // 320 MiB
	// MaxEntries bounds the number of archive entries accepted.
	MaxEntries = 512
)

// Mode identifies whether a schema 2 bundle is a full snapshot or a portable config-only copy.
type Mode string

const (
	// ModeFull includes the complete SQLite database (workspaces + runtime tables).
	ModeFull Mode = "full"
	// ModePortable strips local workspace paths and runtime tables.
	ModePortable Mode = "portable"
)

var (
	// ErrServerRunning is returned when Import is attempted while NgodingMCP is active.
	ErrServerRunning = errors.New("ngodingmcp server is currently running; stop it before importing")
	// ErrInvalidBundle is returned when an archive fails schema, path, or checksum validation.
	ErrInvalidBundle = errors.New("invalid portable bundle")
)

var allowedRootFiles = map[string]bool{
	ManifestFile:       true,
	PortableConfigFile: true,
	SnapshotDBFile:     true,
	"keys.json":        true,
	"oauth.json":       true,
	"env":              true,
}

// Manifest describes the contents and SHA-256 digests of a portable bundle.
type Manifest struct {
	Schema    int               `json:"schema"`
	Mode      Mode              `json:"mode,omitempty"`
	CreatedAt time.Time         `json:"createdAt"`
	Version   string            `json:"version"`
	Files     map[string]string `json:"files"`
	Skipped   []string          `json:"skipped,omitempty"`
}

// ExportOptions configures Export.
type ExportOptions struct {
	ConfigDir string       // defaults to config.Dir()
	OutPath   string       // destination .tar.gz path
	Mode      Mode         // "" keeps legacy schema 1; ModeFull/ModePortable writes schema 2 SQLite snapshot
	Store     *store.Store // optional active store handle for consistent schema 2 snapshot
}

// ExportReport summarizes a completed export.
type ExportReport struct {
	OutPath  string   `json:"outPath"`
	Schema   int      `json:"schema"`
	Mode     Mode     `json:"mode,omitempty"`
	Files    []string `json:"files"`
	Skipped  []string `json:"skipped,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Bytes    int64    `json:"bytes"`
}

// InspectReport summarizes a validated bundle without writing to disk.
type InspectReport struct {
	Manifest    Manifest `json:"manifest"`
	Mode        Mode     `json:"mode"`
	CanFull     bool     `json:"canFull"`
	Files       []string `json:"files"`
	Skills      []string `json:"skills,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
	HasSecrets  bool     `json:"hasSecrets"`
	HasOAuth    bool     `json:"hasOAuth"`
	HasKeys     bool     `json:"hasKeys"`
	HasEnv      bool     `json:"hasEnv"`
	Workspaces  int      `json:"workspaces,omitempty"`
	APIKeys     int      `json:"apiKeys,omitempty"`
	OAuthTokens int      `json:"oauthTokens,omitempty"`
	AuditEvents int      `json:"auditEvents,omitempty"`
}

// ImportOptions configures Import.
type ImportOptions struct {
	ConfigDir        string // defaults to config.Dir()
	ArchivePath      string
	DryRun           bool
	Mode             Mode  // "" defaults to ModePortable; ModeFull requires schema 2 full archive
	IncludeEnv       *bool // nil defaults to true
	NewIdentity      bool  // skip oauth.json / oauth tokens for cloned machines
	KeepLocalAuth    bool  // preserve local token, adminPasswordHash, and clientTokens
	KeepLocalNetwork bool  // preserve local addr, publicUrl, trustedProxies
	// ServerRunning, when non-nil and returning true, aborts Import before touching disk.
	ServerRunning func() bool
}

// ImportReport summarizes an import (or dry-run preview).
type ImportReport struct {
	DryRun        bool     `json:"dryRun"`
	Mode          Mode     `json:"mode,omitempty"`
	Imported      []string `json:"imported"`
	Skipped       []string `json:"skipped,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
	BackupDir     string   `json:"backupDir,omitempty"`
	BackupDB      string   `json:"backupDB,omitempty"`
	RootEmpty     bool     `json:"rootEmpty"`
	SkillsChanged []string `json:"skillsChanged,omitempty"`
}

type archiveEntry struct {
	name string
	data []byte
	mode int64
}

func resolveConfigDir(dir string) (string, error) {
	if strings.TrimSpace(dir) != "" {
		return dir, nil
	}
	p, err := config.Path()
	if err != nil {
		return "", err
	}
	return filepath.Dir(p), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// validateEntryName enforces allowlist, relative path, and anti-traversal rules.
func validateEntryName(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty entry name", ErrInvalidBundle)
	}
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: NUL byte in entry name", ErrInvalidBundle)
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return "", fmt.Errorf("%w: absolute path %q", ErrInvalidBundle, raw)
	}
	normalized := strings.ReplaceAll(raw, `\`, "/")
	for _, part := range strings.Split(normalized, "/") {
		if part == ".." {
			return "", fmt.Errorf("%w: path traversal in %q", ErrInvalidBundle, raw)
		}
	}
	clean := path.Clean(normalized)
	if clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") {
		return "", fmt.Errorf("%w: invalid entry path %q", ErrInvalidBundle, raw)
	}
	if allowedRootFiles[clean] {
		return clean, nil
	}
	if strings.HasPrefix(clean, "skills/") && len(clean) > len("skills/") {
		return clean, nil
	}
	return "", fmt.Errorf("%w: disallowed entry %q", ErrInvalidBundle, raw)
}

// Export writes a portable tar.gz bundle containing stripped config.json,
// optional keys.json, oauth.json, filtered env, and regular files under skills/.
// The output archive is written atomically with mode 0600.
func Export(opts ExportOptions) (ExportReport, error) {
	if opts.Mode != "" {
		return exportSnapshotV2(opts)
	}
	cfgDir, err := resolveConfigDir(opts.ConfigDir)
	if err != nil {
		return ExportReport{}, err
	}
	if strings.TrimSpace(opts.OutPath) == "" {
		return ExportReport{}, errors.New("export output path is required")
	}

	var entries []archiveEntry
	var skipped []string
	var warnings []string

	// config.json -> config.portable.json (prefer SQLite when present; always stripped of workspace paths).
	var cfg config.Config
	if dbCfg, ok, cerr := loadConfigFromStore(cfgDir); cerr != nil {
		return ExportReport{}, fmt.Errorf("read config from store: %w", cerr)
	} else if ok {
		cfg = dbCfg
	} else {
		cfgPath := filepath.Join(cfgDir, "config.json")
		cfgData, err := os.ReadFile(cfgPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				cfgData = []byte("{}")
			} else {
				return ExportReport{}, fmt.Errorf("read config.json: %w", err)
			}
		}
		if err := json.Unmarshal(cfgData, &cfg); err != nil {
			return ExportReport{}, fmt.Errorf("parse config.json: %w", err)
		}
	}
	portableCfg := config.StripWorkspaces(cfg)
	portableJSON, err := json.MarshalIndent(portableCfg, "", "  ")
	if err != nil {
		return ExportReport{}, fmt.Errorf("marshal portable config: %w", err)
	}
	portableJSON = append(portableJSON, '\n')
	entries = append(entries, archiveEntry{name: PortableConfigFile, data: portableJSON, mode: 0o600})

	// Optional root files: keys.json (prefer SQLite api_keys when present), oauth.json.
	for _, name := range []string{"keys.json", "oauth.json"} {
		if name == "keys.json" {
			if data, ok, kerr := exportKeysFromStore(cfgDir); kerr != nil {
				return ExportReport{}, fmt.Errorf("read keys from store: %w", kerr)
			} else if ok {
				entries = append(entries, archiveEntry{name: name, data: data, mode: 0o600})
				continue
			}
		}
		data, err := os.ReadFile(filepath.Join(cfgDir, name))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if name == "oauth.json" {
					if storeOnly, ok, oerr := exportOAuthTokensFromStore(cfgDir); oerr != nil {
						return ExportReport{}, fmt.Errorf("read oauth tokens from store: %w", oerr)
					} else if ok {
						warnings = append(warnings, "exported OAuth tokens from SQLite without oauth.json (signing key/client state omitted)")
						entries = append(entries, archiveEntry{name: name, data: storeOnly, mode: 0o600})
					}
				}
				continue
			}
			return ExportReport{}, fmt.Errorf("read %s: %w", name, err)
		}
		if name == "oauth.json" {
			if overlaid, oerr := overlayOAuthTokensFromStore(cfgDir, data); oerr != nil {
				return ExportReport{}, fmt.Errorf("read oauth tokens from store: %w", oerr)
			} else {
				data = overlaid
			}
		}
		entries = append(entries, archiveEntry{name: name, data: data, mode: 0o600})
	}

	// Optional env file (filtered of local-only session keys).
	envData, err := os.ReadFile(filepath.Join(cfgDir, "env"))
	if err == nil {
		filtered, envSkipped, envWarnings := config.FilterPortableEnv(string(envData))
		skipped = append(skipped, envSkipped...)
		warnings = append(warnings, envWarnings...)
		entries = append(entries, archiveEntry{name: "env", data: []byte(filtered), mode: 0o600})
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
		Schema:    SchemaVersion,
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
		Files:    fileNames,
		Skipped:  skipped,
		Warnings: warnings,
		Bytes:    int64(buf.Len()),
	}, nil
}

func readAndValidateArchive(archivePath string) (Manifest, map[string]archiveEntry, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("open bundle: %w", err)
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: invalid gzip: %v", ErrInvalidBundle, err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	entries := make(map[string]archiveEntry)
	var totalBytes int64
	count := 0

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Manifest{}, nil, fmt.Errorf("%w: read tar: %v", ErrInvalidBundle, err)
		}
		count++
		if count > MaxEntries {
			return Manifest{}, nil, fmt.Errorf("%w: too many entries (max %d)", ErrInvalidBundle, MaxEntries)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return Manifest{}, nil, fmt.Errorf("%w: unsupported entry type %q for %q", ErrInvalidBundle, hdr.Typeflag, hdr.Name)
		}
		cleanName, err := validateEntryName(hdr.Name)
		if err != nil {
			return Manifest{}, nil, err
		}
		if _, dup := entries[cleanName]; dup {
			return Manifest{}, nil, fmt.Errorf("%w: duplicate entry %q", ErrInvalidBundle, cleanName)
		}
		limit := int64(MaxFileBytes)
		if cleanName == SnapshotDBFile {
			limit = int64(MaxDBFileBytes)
		}
		if hdr.Size < 0 || hdr.Size > limit {
			return Manifest{}, nil, fmt.Errorf("%w: entry %q exceeds max size (%d bytes)", ErrInvalidBundle, cleanName, limit)
		}
		data, err := io.ReadAll(io.LimitReader(tr, limit+1))
		if err != nil {
			return Manifest{}, nil, fmt.Errorf("%w: read %q: %v", ErrInvalidBundle, cleanName, err)
		}
		if int64(len(data)) > limit {
			return Manifest{}, nil, fmt.Errorf("%w: entry %q exceeds max size (%d bytes)", ErrInvalidBundle, cleanName, limit)
		}
		totalBytes += int64(len(data))
		if totalBytes > MaxTotalBytes {
			return Manifest{}, nil, fmt.Errorf("%w: bundle exceeds max uncompressed size (%d bytes)", ErrInvalidBundle, MaxTotalBytes)
		}
		mode := int64(0o600)
		if strings.HasPrefix(cleanName, "skills/") && hdr.Mode&0o111 != 0 {
			mode = 0o700
		}
		entries[cleanName] = archiveEntry{name: cleanName, data: data, mode: mode}
	}

	mEntry, ok := entries[ManifestFile]
	if !ok {
		return Manifest{}, nil, fmt.Errorf("%w: missing %s", ErrInvalidBundle, ManifestFile)
	}
	var manifest Manifest
	if err := json.Unmarshal(mEntry.data, &manifest); err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: parse %s: %v", ErrInvalidBundle, ManifestFile, err)
	}
	if manifest.Schema != SchemaVersion && manifest.Schema != SnapshotSchemaVersion {
		return Manifest{}, nil, fmt.Errorf("%w: unsupported schema %d (want %d or %d)", ErrInvalidBundle, manifest.Schema, SchemaVersion, SnapshotSchemaVersion)
	}
	if manifest.Schema == SchemaVersion {
		if _, ok := entries[PortableConfigFile]; !ok {
			return Manifest{}, nil, fmt.Errorf("%w: missing %s", ErrInvalidBundle, PortableConfigFile)
		}
	} else {
		if manifest.Mode != ModeFull && manifest.Mode != ModePortable {
			return Manifest{}, nil, fmt.Errorf("%w: invalid schema 2 mode %q", ErrInvalidBundle, manifest.Mode)
		}
		if _, ok := entries[SnapshotDBFile]; !ok {
			return Manifest{}, nil, fmt.Errorf("%w: missing %s", ErrInvalidBundle, SnapshotDBFile)
		}
	}

	// Verify every manifest file exists and matches SHA-256, and no unlisted files exist.
	for name, wantSum := range manifest.Files {
		cleanName, err := validateEntryName(name)
		if err != nil {
			return Manifest{}, nil, err
		}
		e, ok := entries[cleanName]
		if !ok {
			return Manifest{}, nil, fmt.Errorf("%w: manifest lists missing file %q", ErrInvalidBundle, cleanName)
		}
		if gotSum := sha256Hex(e.data); !strings.EqualFold(gotSum, wantSum) {
			return Manifest{}, nil, fmt.Errorf("%w: checksum mismatch for %q", ErrInvalidBundle, cleanName)
		}
	}
	for name := range entries {
		if name == ManifestFile {
			continue
		}
		if _, ok := manifest.Files[name]; !ok {
			return Manifest{}, nil, fmt.Errorf("%w: unlisted file %q not in manifest", ErrInvalidBundle, name)
		}
	}

	return manifest, entries, nil
}

// Inspect validates archivePath and returns a summary without modifying disk.
func Inspect(archivePath string) (InspectReport, error) {
	manifest, entries, err := readAndValidateArchive(archivePath)
	if err != nil {
		return InspectReport{}, err
	}
	var files []string
	skillSet := make(map[string]bool)
	var warnings []string
	for name := range entries {
		if name == ManifestFile {
			continue
		}
		files = append(files, name)
		if strings.HasPrefix(name, "skills/") {
			parts := strings.SplitN(strings.TrimPrefix(name, "skills/"), "/", 2)
			if parts[0] != "" {
				skillSet[parts[0]] = true
			}
		}
	}
	sort.Strings(files)
	var skills []string
	for s := range skillSet {
		skills = append(skills, s)
	}
	sort.Strings(skills)

	if envEntry, ok := entries["env"]; ok {
		_, _, envWarnings := config.FilterPortableEnv(string(envEntry.data))
		warnings = append(warnings, envWarnings...)
	}
	_, hasOAuth := entries["oauth.json"]
	_, hasKeys := entries["keys.json"]
	_, hasEnv := entries["env"]
	rep := InspectReport{
		Manifest:   manifest,
		Mode:       ModePortable,
		CanFull:    false,
		Files:      files,
		Skills:     skills,
		Warnings:   warnings,
		HasSecrets: hasOAuth || hasKeys || hasEnv || len(files) > 0,
		HasOAuth:   hasOAuth,
		HasKeys:    hasKeys,
		HasEnv:     hasEnv,
	}
	if manifest.Schema == SnapshotSchemaVersion {
		rep.Mode = manifest.Mode
		rep.CanFull = manifest.Mode == ModeFull
		counts, err := inspectSnapshotDB(entries[SnapshotDBFile].data)
		if err != nil {
			return InspectReport{}, err
		}
		rep.Workspaces = counts.Workspaces
		rep.APIKeys = counts.APIKeys
		rep.OAuthTokens = counts.OAuthTokens
		rep.AuditEvents = counts.AuditEvents
		rep.HasKeys = counts.APIKeys > 0
		rep.HasOAuth = counts.OAuthTokens > 0
		rep.HasSecrets = true
	}
	return rep, nil
}

// Import validates archivePath and transactionally imports it into ConfigDir
// while preserving local workspace bindings (Root, Workspaces, WorkspaceRoots).
func Import(opts ImportOptions) (ImportReport, error) {
	if !opts.DryRun && opts.ServerRunning != nil && opts.ServerRunning() {
		return ImportReport{}, ErrServerRunning
	}
	cfgDir, err := resolveConfigDir(opts.ConfigDir)
	if err != nil {
		return ImportReport{}, err
	}
	manifest, entries, err := readAndValidateArchive(opts.ArchivePath)
	if err != nil {
		return ImportReport{}, err
	}
	if manifest.Schema == SnapshotSchemaVersion {
		return importSnapshotV2(opts, cfgDir, manifest, entries)
	}
	if opts.Mode == ModeFull {
		return ImportReport{}, fmt.Errorf("%w: full restore requires a schema 2 full backup archive", ErrInvalidBundle)
	}

	var portableCfg config.Config
	if err := json.Unmarshal(entries[PortableConfigFile].data, &portableCfg); err != nil {
		return ImportReport{}, fmt.Errorf("%w: parse %s: %v", ErrInvalidBundle, PortableConfigFile, err)
	}
	// Pre-validate keys.json and oauth.json before touching disk or SQLite.
	var (
		hasKeysPayload bool
		apiKeyRecs     []store.APIKeyRecord
	)
	if e, ok := entries["keys.json"]; ok {
		recs, perr := parseKeysPayload(e.data)
		if perr != nil {
			return ImportReport{}, fmt.Errorf("%w: parse keys.json: %v", ErrInvalidBundle, perr)
		}
		hasKeysPayload = true
		apiKeyRecs = recs
	}
	var (
		hasOAuthPayload bool
		oauthLiveRecs   []store.OAuthRefreshTokenRecord
		oauthConsRecs   []store.OAuthConsumedTokenRecord
	)
	if e, ok := entries["oauth.json"]; ok && !opts.NewIdentity {
		live, cons, perr := parseOAuthTokensPayload(e.data)
		if perr != nil {
			return ImportReport{}, fmt.Errorf("%w: parse oauth.json: %v", ErrInvalidBundle, perr)
		}
		hasOAuthPayload = true
		oauthLiveRecs = live
		oauthConsRecs = cons
	}
	// Enforce workspace stripping even on manually crafted bundles.
	portableCfg = config.StripWorkspaces(portableCfg)

	var localCfg config.Config
	cfgPath := filepath.Join(cfgDir, "config.json")
	if dbCfg, ok, cerr := loadConfigFromStore(cfgDir); cerr != nil {
		return ImportReport{}, fmt.Errorf("read local config from store: %w", cerr)
	} else if ok {
		localCfg = dbCfg
	} else if raw, readErr := os.ReadFile(cfgPath); readErr == nil {
		if err := json.Unmarshal(raw, &localCfg); err != nil {
			return ImportReport{}, fmt.Errorf("local config.json is invalid JSON; fix or remove it first: %w", err)
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return ImportReport{}, fmt.Errorf("read local config.json: %w", readErr)
	}

	merged := config.MergePortable(localCfg, portableCfg, config.MergeOptions{
		KeepLocalAuth:    opts.KeepLocalAuth,
		KeepLocalNetwork: opts.KeepLocalNetwork,
	})
	mergedJSON, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return ImportReport{}, err
	}
	mergedJSON = append(mergedJSON, '\n')

	report := ImportReport{
		DryRun:    opts.DryRun,
		RootEmpty: strings.TrimSpace(merged.Root) == "",
	}

	type filePlan struct {
		rel  string
		dest string
		data []byte
		mode fs.FileMode
	}
	var plans []filePlan
	plans = append(plans, filePlan{rel: "config.json", dest: cfgPath, data: mergedJSON, mode: 0o600})

	skillSet := make(map[string]bool)
	var entryNames []string
	for name := range entries {
		entryNames = append(entryNames, name)
	}
	sort.Strings(entryNames)

	for _, name := range entryNames {
		if name == ManifestFile || name == PortableConfigFile {
			continue
		}
		if name == "oauth.json" && opts.NewIdentity {
			report.Skipped = append(report.Skipped, "oauth.json (--new-identity)")
			continue
		}
		e := entries[name]
		if name == "env" {
			filtered, envSkipped, envWarnings := config.FilterPortableEnv(string(e.data))
			if opts.KeepLocalAuth {
				filtered, envSkipped = stripEnvKey(filtered, "NGODINGMCP_TOKEN", envSkipped)
			}
			report.Skipped = append(report.Skipped, envSkipped...)
			report.Warnings = append(report.Warnings, envWarnings...)
			plans = append(plans, filePlan{rel: name, dest: filepath.Join(cfgDir, name), data: []byte(filtered), mode: 0o600})
			continue
		}
		if strings.HasPrefix(name, "skills/") {
			parts := strings.SplitN(strings.TrimPrefix(name, "skills/"), "/", 2)
			if parts[0] != "" {
				skillSet[parts[0]] = true
			}
		}
		plans = append(plans, filePlan{
			rel:  name,
			dest: filepath.Join(cfgDir, filepath.FromSlash(name)),
			data: e.data,
			mode: fs.FileMode(e.mode),
		})
	}

	for _, p := range plans {
		report.Imported = append(report.Imported, p.rel)
	}
	for s := range skillSet {
		report.SkillsChanged = append(report.SkillsChanged, s)
	}
	sort.Strings(report.SkillsChanged)

	if opts.DryRun {
		return report, nil
	}

	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return ImportReport{}, err
	}
	// Stage all files in cfgDir so renames stay on the same filesystem.
	stageDir, err := os.MkdirTemp(cfgDir, ".bundle-stage-*")
	if err != nil {
		return ImportReport{}, err
	}
	defer os.RemoveAll(stageDir)

	type stagedFile struct {
		plan      filePlan
		stagePath string
		backup    string
		existed   bool
	}
	staged := make([]stagedFile, 0, len(plans))
	for _, p := range plans {
		sp := filepath.Join(stageDir, filepath.FromSlash(p.rel))
		if err := os.MkdirAll(filepath.Dir(sp), 0o700); err != nil {
			return ImportReport{}, err
		}
		if err := os.WriteFile(sp, p.data, p.mode); err != nil {
			return ImportReport{}, err
		}
		if err := os.Chmod(sp, p.mode); err != nil {
			return ImportReport{}, err
		}
		_, statErr := os.Stat(p.dest)
		staged = append(staged, stagedFile{
			plan:      p,
			stagePath: sp,
			existed:   statErr == nil,
		})
	}

	backupDir, err := os.MkdirTemp(cfgDir, "backup-"+time.Now().UTC().Format("20060102T150405Z")+"-*")
	if err != nil {
		return ImportReport{}, err
	}
	for i := range staged {
		if !staged[i].existed {
			continue
		}
		bp := filepath.Join(backupDir, filepath.FromSlash(staged[i].plan.rel))
		if err := os.MkdirAll(filepath.Dir(bp), 0o700); err != nil {
			_ = os.RemoveAll(backupDir)
			return ImportReport{}, err
		}
		oldData, err := os.ReadFile(staged[i].plan.dest)
		if err != nil {
			_ = os.RemoveAll(backupDir)
			return ImportReport{}, err
		}
		if err := os.WriteFile(bp, oldData, 0o600); err != nil {
			_ = os.RemoveAll(backupDir)
			return ImportReport{}, err
		}
		staged[i].backup = bp
	}

	applied := 0
	rollback := func() {
		for i := applied - 1; i >= 0; i-- {
			sf := staged[i]
			if sf.existed && sf.backup != "" {
				_ = os.Rename(sf.backup, sf.plan.dest)
			} else {
				_ = os.Remove(sf.plan.dest)
			}
		}
		_ = os.RemoveAll(backupDir)
	}

	// Apply filesystem changes first so any MkdirAll/Rename failure rolls back
	// before SQLite is mutated. If SQLite sync fails after files move, rollback
	// restores every file from backupDir so both sides stay consistent.
	for _, sf := range staged {
		if err := os.MkdirAll(filepath.Dir(sf.plan.dest), 0o700); err != nil {
			rollback()
			return ImportReport{}, err
		}
		if err := os.Rename(sf.stagePath, sf.plan.dest); err != nil {
			rollback()
			return ImportReport{}, fmt.Errorf("apply %s: %w", sf.plan.rel, err)
		}
		applied++
	}
	if err := syncBundleToStore(cfgDir, merged, hasKeysPayload, apiKeyRecs, hasOAuthPayload, oauthLiveRecs, oauthConsRecs); err != nil {
		rollback()
		return ImportReport{}, fmt.Errorf("sync bundle to SQLite: %w", err)
	}
	report.BackupDir = backupDir
	return report, nil
}

// bundleDBPath resolves the SQLite store path matching internal/app/core.go:
// NGODINGMCP_DB_PATH overrides the default cfgDir/ngodingmcp.db ("off" disables).
func bundleDBPath(cfgDir string) string {
	if env := strings.TrimSpace(os.Getenv("NGODINGMCP_DB_PATH")); env != "" {
		if strings.EqualFold(env, "off") || strings.EqualFold(env, "none") || strings.EqualFold(env, "false") || env == "0" {
			return ""
		}
		return env
	}
	return filepath.Join(cfgDir, store.DefaultDBFile)
}

func exportKeysFromStore(cfgDir string) ([]byte, bool, error) {
	dbPath := bundleDBPath(cfgDir)
	if dbPath == "" {
		return nil, false, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("stat %s: %w", dbPath, err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return nil, false, err
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	recs, err := st.ListAPIKeys(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(recs) == 0 {
		done, merr := st.HasImportMarker(ctx, "legacy_keys_json")
		if merr != nil {
			return nil, false, fmt.Errorf("check import marker legacy_keys_json: %w", merr)
		}
		if !done {
			return nil, false, nil
		}
	}
	keys := make([]auth.APIKey, len(recs))
	for i, r := range recs {
		scopes := make([]auth.Scope, len(r.Scopes))
		for j, sc := range r.Scopes {
			scopes[j] = auth.Scope(sc)
		}
		keys[i] = auth.APIKey{
			ID:        r.ID,
			Name:      r.Name,
			Prefix:    r.Prefix,
			Hash:      r.KeyHash,
			Scopes:    scopes,
			CreatedAt: r.CreatedAt,
			ExpiresAt: r.ExpiresAt,
			RevokedAt: r.RevokedAt,
		}
	}
	payload := struct {
		Keys []auth.APIKey `json:"keys"`
	}{Keys: keys}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(b, '\n'), true, nil
}

func parseKeysPayload(raw []byte) ([]store.APIKeyRecord, error) {
	var kf struct {
		Keys []auth.APIKey `json:"keys"`
	}
	if err := json.Unmarshal(raw, &kf); err != nil {
		return nil, err
	}
	recs := make([]store.APIKeyRecord, len(kf.Keys))
	for i, k := range kf.Keys {
		scopes := make([]string, len(k.Scopes))
		for j, sc := range k.Scopes {
			scopes[j] = string(sc)
		}
		recs[i] = store.APIKeyRecord{
			ID:        k.ID,
			Name:      k.Name,
			Prefix:    k.Prefix,
			KeyHash:   k.Hash,
			Scopes:    scopes,
			CreatedAt: k.CreatedAt,
			ExpiresAt: k.ExpiresAt,
			RevokedAt: k.RevokedAt,
		}
	}
	return recs, nil
}

func exportOAuthTokensFromStore(cfgDir string) ([]byte, bool, error) {
	dbPath := bundleDBPath(cfgDir)
	if dbPath == "" {
		return nil, false, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("stat %s: %w", dbPath, err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return nil, false, err
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	liveRecs, consRecs, err := st.LoadOAuthTokens(ctx, time.Now().UTC())
	if err != nil {
		return nil, false, err
	}
	if len(liveRecs) == 0 && len(consRecs) == 0 {
		return nil, false, nil
	}
	doc := buildOAuthTokensDoc(map[string]any{}, liveRecs, consRecs)
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(b, '\n'), true, nil
}

func buildOAuthTokensDoc(doc map[string]any, liveRecs []store.OAuthRefreshTokenRecord, consRecs []store.OAuthConsumedTokenRecord) map[string]any {
	live := make([]oauth.PersistedRefreshToken, len(liveRecs))
	for i, r := range liveRecs {
		live[i] = oauth.PersistedRefreshToken{
			Hash:      r.TokenHash,
			ClientID:  r.ClientID,
			Scope:     r.Scope,
			Family:    r.FamilyID,
			Resource:  r.Resource,
			SessionID: r.SessionID,
			ExpiresAt: r.ExpiresAt.Unix(),
		}
	}
	consumed := make([]oauth.PersistedConsumedToken, len(consRecs))
	for i, r := range consRecs {
		consumed[i] = oauth.PersistedConsumedToken{
			Hash:      r.TokenHash,
			Family:    r.FamilyID,
			ExpiresAt: r.ExpiresAt.Unix(),
		}
	}
	if len(live) > 0 {
		doc["refreshTokens"] = live
	} else {
		delete(doc, "refreshTokens")
	}
	if len(consumed) > 0 {
		doc["consumedRefreshTokens"] = consumed
	} else {
		delete(doc, "consumedRefreshTokens")
	}
	return doc
}

func overlayOAuthTokensFromStore(cfgDir string, raw []byte) ([]byte, error) {
	dbPath := bundleDBPath(cfgDir)
	if dbPath == "" {
		return raw, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return raw, nil
		}
		return nil, fmt.Errorf("stat %s: %w", dbPath, err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	liveRecs, consRecs, err := st.LoadOAuthTokens(ctx, now)
	if err != nil {
		return nil, err
	}
	if len(liveRecs) == 0 && len(consRecs) == 0 {
		done, merr := st.HasImportMarker(ctx, "legacy_oauth_tokens")
		if merr != nil {
			return nil, fmt.Errorf("check import marker legacy_oauth_tokens: %w", merr)
		}
		if !done {
			return raw, nil
		}
	}

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse oauth.json: %w", err)
	}
	doc = buildOAuthTokensDoc(doc, liveRecs, consRecs)
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func parseOAuthTokensPayload(raw []byte) ([]store.OAuthRefreshTokenRecord, []store.OAuthConsumedTokenRecord, error) {
	var payload struct {
		RefreshTokens         []oauth.PersistedRefreshToken  `json:"refreshTokens"`
		ConsumedRefreshTokens []oauth.PersistedConsumedToken `json:"consumedRefreshTokens"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, err
	}
	liveRecs := make([]store.OAuthRefreshTokenRecord, len(payload.RefreshTokens))
	for i, r := range payload.RefreshTokens {
		liveRecs[i] = store.OAuthRefreshTokenRecord{
			TokenHash: r.Hash,
			ClientID:  r.ClientID,
			Scope:     r.Scope,
			FamilyID:  r.Family,
			SessionID: r.SessionID,
			ExpiresAt: time.Unix(r.ExpiresAt, 0).UTC(),
		}
	}
	consRecs := make([]store.OAuthConsumedTokenRecord, len(payload.ConsumedRefreshTokens))
	for i, r := range payload.ConsumedRefreshTokens {
		consRecs[i] = store.OAuthConsumedTokenRecord{
			TokenHash: r.Hash,
			FamilyID:  r.Family,
			ExpiresAt: time.Unix(r.ExpiresAt, 0).UTC(),
		}
	}
	return liveRecs, consRecs, nil
}

const (
	bundleConfigSettingKey   = "app_config"
	bundleConfigImportMarker = "legacy_config_json"
)

type bundleWorkspaceExtra struct {
	AllowSensitive *bool    `json:"allowSensitive,omitempty"`
	MaxFileBytes   int64    `json:"maxFileBytes,omitempty"`
	RunTier        string   `json:"runTier,omitempty"`
	CustomAllow    []string `json:"customAllow,omitempty"`
	CustomDeny     []string `json:"customDeny,omitempty"`
}

func loadConfigFromStore(cfgDir string) (config.Config, bool, error) {
	dbPath := bundleDBPath(cfgDir)
	if dbPath == "" {
		return config.Config{}, false, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return config.Config{}, false, nil
		}
		return config.Config{}, false, fmt.Errorf("stat %s: %w", dbPath, err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return config.Config{}, false, err
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rec, ok, err := st.GetSetting(ctx, bundleConfigSettingKey)
	if err != nil {
		return config.Config{}, false, err
	}
	wsRecs, err := st.ListWorkspaces(ctx)
	if err != nil {
		return config.Config{}, false, err
	}
	tokRecs, err := st.ListClientTokens(ctx)
	if err != nil {
		return config.Config{}, false, err
	}
	if !ok && len(wsRecs) == 0 && len(tokRecs) == 0 {
		done, merr := st.HasImportMarker(ctx, bundleConfigImportMarker)
		if merr != nil {
			return config.Config{}, false, fmt.Errorf("check import marker %s: %w", bundleConfigImportMarker, merr)
		}
		if !done {
			return config.Config{}, false, nil
		}
	}
	var c config.Config
	if rec.ValueJSON != "" {
		if err := json.Unmarshal([]byte(rec.ValueJSON), &c); err != nil {
			return config.Config{}, false, err
		}
	}
	for _, r := range wsRecs {
		sw := config.SavedWorkspace{Name: r.Name, Path: r.Path}
		if r.SettingsJSON != "" {
			var extra bundleWorkspaceExtra
			if err := json.Unmarshal([]byte(r.SettingsJSON), &extra); err != nil {
				return config.Config{}, false, fmt.Errorf("parse workspace %q settings_json: %w", r.Name, err)
			}
			sw.AllowSensitive = extra.AllowSensitive
			sw.MaxFileBytes = extra.MaxFileBytes
			sw.RunTier = extra.RunTier
			sw.CustomAllow = extra.CustomAllow
			sw.CustomDeny = extra.CustomDeny
		}
		c.Workspaces = append(c.Workspaces, sw)
	}
	for _, t := range tokRecs {
		c.ClientTokens = append(c.ClientTokens, config.ClientToken{Label: t.Label, Token: t.TokenValue})
	}
	return c, true, nil
}

func syncBundleToStore(
	cfgDir string,
	c config.Config,
	replaceKeys bool,
	apiKeys []store.APIKeyRecord,
	replaceOAuth bool,
	oauthLive []store.OAuthRefreshTokenRecord,
	oauthCons []store.OAuthConsumedTokenRecord,
) error {
	dbPath := bundleDBPath(cfgDir)
	if dbPath == "" {
		return nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", dbPath, err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	base := c
	base.Workspaces = nil
	base.ClientTokens = nil
	data, err := json.Marshal(base)
	if err != nil {
		return err
	}
	wsRecs := make([]store.WorkspaceRecord, 0, len(c.Workspaces))
	for _, w := range c.Workspaces {
		if w.Name == "" || w.Path == "" {
			continue
		}
		extraJSON, err := json.Marshal(bundleWorkspaceExtra{
			AllowSensitive: w.AllowSensitive,
			MaxFileBytes:   w.MaxFileBytes,
			RunTier:        w.RunTier,
			CustomAllow:    w.CustomAllow,
			CustomDeny:     w.CustomDeny,
		})
		if err != nil {
			return err
		}
		wsRecs = append(wsRecs, store.WorkspaceRecord{Name: w.Name, Path: w.Path, SettingsJSON: string(extraJSON)})
	}
	tokRecs := make([]store.ClientTokenRecord, 0, len(c.ClientTokens))
	for _, t := range c.ClientTokens {
		if t.Label == "" {
			continue
		}
		tokRecs = append(tokRecs, store.ClientTokenRecord{Label: t.Label, TokenValue: t.Token})
	}
	markers := []string{bundleConfigImportMarker}
	if replaceKeys {
		markers = append(markers, "legacy_keys_json")
	}
	if replaceOAuth {
		markers = append(markers, "legacy_oauth_tokens")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return st.SyncBundleAtomic(ctx, store.BundleSyncInput{
		ConfigKey:          bundleConfigSettingKey,
		ConfigValueJSON:    string(data),
		Workspaces:         wsRecs,
		ClientTokens:       tokRecs,
		ReplaceAPIKeys:     replaceKeys,
		APIKeys:            apiKeys,
		ReplaceOAuthTokens: replaceOAuth,
		OAuthLive:          oauthLive,
		OAuthConsumed:      oauthCons,
		Markers:            markers,
	}, time.Now().UTC())
}

func stripEnvKey(raw, target string, skipped []string) (string, []string) {
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, target+"=") {
			skipped = append(skipped, "env:"+target+" (--keep-local-auth)")
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), skipped
}
