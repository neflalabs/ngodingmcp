package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"ngodingmcp/internal/app"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/store"
)

func resolveCLIDBPath() (string, bool) {
	dbPath := strings.TrimSpace(os.Getenv("NGODINGMCP_DB_PATH"))
	if strings.EqualFold(dbPath, "off") {
		return "", false
	}
	if dbPath == "" {
		if p, err := store.DefaultDBPath(); err == nil {
			dbPath = p
		}
	}
	return dbPath, dbPath != ""
}

// attachConfigStore attaches the unified SQLite config backend for CLI commands.
// When requireExists is false, a missing DB file leaves the legacy config.json
// backend active (read-only startup probing before NewCore creates the DB).
// When the DB file exists (or requireExists is true), any open or legacy-import
// error fails closed instead of silently reading/writing stale config.json.
func attachConfigStore(requireExists bool) (cleanup func(), dbPath string, err error) {
	noop := func() {}
	dbPath, enabled := resolveCLIDBPath()
	if !enabled {
		return noop, "", nil
	}
	if !requireExists {
		if _, serr := os.Stat(dbPath); errors.Is(serr, os.ErrNotExist) {
			return noop, dbPath, nil
		}
	}
	st, serr := store.Open(dbPath)
	if serr != nil {
		return noop, dbPath, fmt.Errorf("open SQLite store %s: %w (set NGODINGMCP_DB_PATH=off to bypass)", dbPath, serr)
	}
	if cfgPath, cerr := config.Path(); cerr == nil {
		if ierr := app.ImportLegacyConfig(st, cfgPath, nil); ierr != nil {
			_ = st.Close()
			return noop, dbPath, fmt.Errorf("import legacy config.json into SQLite: %w", ierr)
		}
	}
	config.SetBackend(app.NewConfigBackend(st))
	return func() {
		config.SetBackend(nil)
		_ = st.Close()
	}, dbPath, nil
}
