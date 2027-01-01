package webui

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/procman"
	"ngodingmcp/internal/workspace"
)

// ResolvedWorkspace is the per-request workspace entry resolved from the
// workspace pool for a Web UI tab or device.
type ResolvedWorkspace struct {
	Name      string
	Workspace *workspace.Workspace
	Processes *procman.Manager
}

// WorkspaceResolver resolves a saved workspace name to its pooled runtime
// entry. Without one, the UI falls back to its default u.ws and u.procs.
type WorkspaceResolver interface {
	ResolveWorkspace(name string) (ResolvedWorkspace, error)
}

type resolvedWorkspaceKey struct{}

// SetWorkspaceResolver attaches a per-request workspace resolver so each
// browser tab or device can operate on its own workspace independently.
func (u *UI) SetWorkspaceResolver(r WorkspaceResolver) { u.wsResolver = r }

func requestedWorkspaceName(r *http.Request) string {
	if name := strings.TrimSpace(r.Header.Get("X-Workspace")); name != "" {
		return name
	}
	return strings.TrimSpace(r.URL.Query().Get("ws"))
}

func (u *UI) withResolvedWorkspace(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name := requestedWorkspaceName(r); name != "" && u.wsResolver != nil {
			res, err := u.wsResolver.ResolveWorkspace(name)
			if err != nil {
				writeWorkspaceErr(w, err)
				return
			}
			ctx := context.WithValue(r.Context(), resolvedWorkspaceKey{}, res)
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

func (u *UI) requestWS(r *http.Request) *workspace.Workspace {
	if res, ok := r.Context().Value(resolvedWorkspaceKey{}).(ResolvedWorkspace); ok && res.Workspace != nil {
		return res.Workspace
	}
	return u.ws
}

func (u *UI) requestProcs(r *http.Request) *procman.Manager {
	if res, ok := r.Context().Value(resolvedWorkspaceKey{}).(ResolvedWorkspace); ok && res.Workspace != nil {
		return res.Processes
	}
	return u.activeProcs()
}

// Workspaces is what the workspace selector needs from the server. The app
// package implements it, because switching also touches the command runner
// and the process manager.
type Workspaces interface {
	List() (WorkspaceList, error)
	// Save creates a saved workspace (original == "") or updates the one
	// named original.
	Save(original string, in WorkspaceInput) (WorkspaceList, error)
	Delete(name string) (WorkspaceList, error)
	// Switch makes the saved workspace name active. When background
	// processes run and stopProcesses is false it returns a
	// *ProcessesRunningError and changes nothing.
	Switch(ctx context.Context, name string, stopProcesses bool) (SwitchResult, error)
}

// WorkspaceRootsEditor is optionally implemented by Workspaces to update the
// configured workspaceRoots list directly from the Web UI.
type WorkspaceRootsEditor interface {
	SaveRoots(roots []string) (WorkspaceList, error)
}

// WorkspaceRootsProvider is optionally implemented by Workspaces to expose
// configured workspaceRoots and saved workspace paths without running discovery,
// process listing, or session enumeration.
type WorkspaceRootsProvider interface {
	ConfiguredRootsAndSaved() (roots []string, savedPaths []string)
}

// WorkspaceInput is the body of a create or update request. Nil or zero
// settings inherit the global defaults.
type WorkspaceInput struct {
	Name           string   `json:"name"`
	Path           string   `json:"path"`
	AllowSensitive *bool    `json:"allowSensitive"`
	MaxFileBytes   int64    `json:"maxFileBytes"`
	RunTier        string   `json:"runTier,omitempty"`
	CustomAllow    []string `json:"customAllow,omitempty"`
	CustomDeny     []string `json:"customDeny,omitempty"`
}

// WorkspaceItem is one saved workspace in a listing.
type WorkspaceItem struct {
	Name           string   `json:"name"`
	Path           string   `json:"path"`
	AllowSensitive *bool    `json:"allowSensitive"`
	MaxFileBytes   int64    `json:"maxFileBytes"`
	RunTier        string   `json:"runTier,omitempty"`
	CustomAllow    []string `json:"customAllow,omitempty"`
	CustomDeny     []string `json:"customDeny,omitempty"`
	Active         bool     `json:"active"`
	// Missing is true when the folder no longer exists.
	Missing bool `json:"missing"`
	// Discovered is true when the workspace was auto-discovered from workspaceRoots.
	Discovered bool `json:"discovered,omitempty"`
}

// WorkspaceDefaults are the global settings the server was started with.
type WorkspaceDefaults struct {
	AllowSensitive bool  `json:"allowSensitive"`
	MaxFileBytes   int64 `json:"maxFileBytes"`
}

// ActiveSessionItem is a read-only summary of an active MCP client session.
type ActiveSessionItem struct {
	ShortID  string `json:"shortId"`
	Name     string `json:"name"`
	Root     string `json:"root"`
	Label    string `json:"label,omitempty"`
	LastSeen string `json:"lastSeen"`
}

// WorkspaceList is the selector state.
type WorkspaceList struct {
	// ActiveRoot is the folder in use now; ActiveName is its saved name, or
	// empty when that folder is not saved yet.
	ActiveRoot string `json:"activeRoot"`
	ActiveName string `json:"activeName"`
	// Effective are the settings in force for the active workspace.
	Effective  WorkspaceDefaults `json:"effective"`
	Defaults   WorkspaceDefaults `json:"defaults"`
	Workspaces []WorkspaceItem   `json:"workspaces"`
	// WorkspaceRoots lists configured auto-discovery roots.
	WorkspaceRoots []string `json:"workspaceRoots,omitempty"`
	// RunningProcesses names the background processes a switch would stop.
	RunningProcesses []string `json:"runningProcesses"`
	// ActiveSessions lists active MCP client sessions and their workspaces.
	ActiveSessions []ActiveSessionItem `json:"activeSessions"`
}

// SwitchResult reports a completed switch.
type SwitchResult struct {
	Name             string            `json:"name"`
	Root             string            `json:"root"`
	Effective        WorkspaceDefaults `json:"effective"`
	StoppedProcesses []string          `json:"stoppedProcesses"`
}

// Errors returned by a Workspaces implementation.
var (
	ErrWorkspaceNotFound = errors.New("saved workspace not found")
	ErrWorkspaceExists   = errors.New("a saved workspace with this name already exists")
	ErrWorkspaceInvalid  = errors.New("invalid workspace")
)

// ProcessesRunningError blocks a switch until the user agrees to stop the
// background processes of the current workspace.
type ProcessesRunningError struct{ Names []string }

func (e *ProcessesRunningError) Error() string {
	return "background processes are still running: " + strings.Join(e.Names, ", ")
}

// SetWorkspaces attaches the workspace selector. Without it the selector
// endpoints are not registered.
func (u *UI) SetWorkspaces(w Workspaces) { u.workspaces = w }

func (u *UI) addWorkspaceRoutes(mux *http.ServeMux) {
	if u.workspaces == nil {
		return
	}
	mux.Handle("GET /workspaces", u.withResolvedWorkspace(http.HandlerFunc(u.handleWorkspaces)))
	mux.HandleFunc("GET /workspaces/browse", u.handleBrowseWorkspaceDirs)
	mux.HandleFunc("POST /workspaces/mkdir", u.handleCreateWorkspaceDir)
	mux.HandleFunc("PUT /workspaces/roots", u.handleSaveWorkspaceRoots)
	mux.HandleFunc("POST /workspaces", u.handleCreateWorkspace)
	mux.HandleFunc("PUT /workspaces/{name}", u.handleUpdateWorkspace)
	mux.HandleFunc("DELETE /workspaces/{name}", u.handleDeleteWorkspace)
	mux.HandleFunc("POST /workspaces/{name}/activate", u.handleActivateWorkspace)
}

// holdWorkspace keeps the workspace from being switched while a file request
// runs, so one request never mixes two workspace roots.
func (u *UI) holdWorkspace(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release := u.requestWS(r).Hold()
		defer release()
		next.ServeHTTP(w, r)
	})
}

func (u *UI) handleWorkspaces(w http.ResponseWriter, r *http.Request) {
	list, err := u.workspaces.List()
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	if res, ok := r.Context().Value(resolvedWorkspaceKey{}).(ResolvedWorkspace); ok && res.Workspace != nil {
		list.ActiveName = res.Name
		list.ActiveRoot = res.Workspace.Root()
		list.Effective = WorkspaceDefaults{
			AllowSensitive: res.Workspace.Current().AllowSensitive,
			MaxFileBytes:   res.Workspace.MaxRead(),
		}
		for i := range list.Workspaces {
			list.Workspaces[i].Active = list.Workspaces[i].Name == res.Name
		}
		if res.Processes != nil {
			running := []string{}
			for _, p := range res.Processes.List() {
				if p.Running {
					running = append(running, p.Name)
				}
			}
			list.RunningProcesses = running
		} else {
			list.RunningProcesses = []string{}
		}
	}
	if p, ok := auth.PrincipalFrom(r.Context()); ok && !p.Has(auth.ScopeAdmin) {
		list.ActiveRoot = filepath.Base(list.ActiveRoot)
		list.WorkspaceRoots = nil
		for i := range list.Workspaces {
			list.Workspaces[i].Path = filepath.Base(list.Workspaces[i].Path)
		}
		if len(list.ActiveSessions) > 0 {
			sessions := make([]ActiveSessionItem, len(list.ActiveSessions))
			for i, s := range list.ActiveSessions {
				s.Root = filepath.Base(s.Root)
				sessions[i] = s
			}
			list.ActiveSessions = sessions
		}
	}
	writeJSON(w, http.StatusOK, list)
}

type workspaceRootsRequest struct {
	WorkspaceRoots []string `json:"workspaceRoots"`
}

type browseDirEntry struct {
	Name       string   `json:"name"`
	Path       string   `json:"path"`
	Registered string   `json:"registered,omitempty"`
	Markers    []string `json:"markers,omitempty"`
}

type browseDirsResponse struct {
	Path        string           `json:"path"`
	Parent      string           `json:"parent"`
	Home        string           `json:"home"`
	HomeInScope bool             `json:"homeInScope"`
	Scope       string           `json:"scope"`
	Roots       []string         `json:"roots,omitempty"`
	Dirs        []browseDirEntry `json:"dirs"`
}

const maxFolderNameLen = 128

func validateNewFolderName(name string) error {
	if name == "" {
		return errors.New("folder name must not be empty")
	}
	if name == "." || name == ".." {
		return errors.New("invalid folder name")
	}
	if utf8.RuneCountInString(name) > maxFolderNameLen {
		return errors.New("folder name is too long")
	}
	if strings.ContainsAny(name, "/\\") {
		return errors.New("folder name must not contain path separators")
	}
	if strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return errors.New("folder name contains invalid control characters")
	}
	return nil
}

func (u *UI) resolveConfiguredRoots() ([]string, map[string]string) {
	if u.workspaces == nil {
		return nil, nil
	}
	var rawRoots []string
	reg := make(map[string]string)
	if rp, ok := u.workspaces.(WorkspaceRootsProvider); ok {
		var savedPaths []string
		rawRoots, savedPaths = rp.ConfiguredRootsAndSaved()
		for _, p := range savedPaths {
			if resolved, err := workspace.ResolveRoot(p); err == nil {
				reg[resolved] = "saved"
			}
		}
	} else {
		list, err := u.workspaces.List()
		if err != nil {
			return nil, nil
		}
		rawRoots = list.WorkspaceRoots
		for _, w := range list.Workspaces {
			if resolved, err := workspace.ResolveRoot(w.Path); err == nil {
				if w.Discovered {
					if _, exists := reg[resolved]; !exists {
						reg[resolved] = "discovered"
					}
				} else {
					reg[resolved] = "saved"
				}
			}
		}
	}
	var roots []string
	seen := make(map[string]bool, len(rawRoots))
	for _, r := range rawRoots {
		if resolved, err := workspace.ResolveRoot(r); err == nil && !seen[resolved] {
			seen[resolved] = true
			roots = append(roots, resolved)
		}
	}
	return roots, reg
}

func isInsideAnyRoot(roots []string, target string) bool {
	for _, r := range roots {
		if workspace.IsInsideOrEqual(r, target) {
			return true
		}
	}
	return false
}

func dirProjectMarkers(dirPath string) []string {
	var markers []string
	if _, err := os.Stat(filepath.Join(dirPath, ".git")); err == nil {
		markers = append(markers, "git")
	}
	if info, err := os.Stat(filepath.Join(dirPath, "SKILL.md")); err == nil && !info.IsDir() {
		markers = append(markers, "skill")
	}
	return markers
}

func (u *UI) handleBrowseWorkspaceDirs(w http.ResponseWriter, r *http.Request) {
	home, _ := os.UserHomeDir()
	resolvedHome := ""
	if home != "" {
		if rh, err := workspace.ResolveRoot(home); err == nil {
			resolvedHome = rh
		}
	}
	q := r.URL.Query()
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
	if scope != "roots" {
		scope = "all"
	}
	showHidden := q.Get("hidden") == "1" || strings.EqualFold(q.Get("hidden"), "true")
	mode := strings.ToLower(strings.TrimSpace(q.Get("mode")))

	roots, regMap := u.resolveConfiguredRoots()
	enforceRoots := scope == "roots" && len(roots) > 0

	raw := strings.TrimSpace(q.Get("path"))
	target := raw
	if target == "" {
		if enforceRoots {
			target = roots[0]
		} else if resolvedHome != "" {
			target = resolvedHome
		} else if home != "" {
			target = home
		} else {
			target = "/"
		}
	} else if target == "~" {
		if resolvedHome != "" {
			target = resolvedHome
		} else if home != "" {
			target = home
		} else {
			target = "/"
		}
	} else if strings.HasPrefix(target, "~/") && home != "" {
		target = filepath.Join(home, target[2:])
	}
	target = filepath.Clean(target)
	if !filepath.IsAbs(target) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path must be absolute"})
		return
	}
	if resolved, err := workspace.ResolveRoot(target); err == nil {
		target = resolved
	} else if enforceRoots {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "directory is not readable or does not exist"})
		return
	}

	if enforceRoots && !isInsideAnyRoot(roots, target) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "folder is outside configured workspaceRoots"})
		return
	}

	entries, err := os.ReadDir(target)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "directory is not readable or does not exist"})
		return
	}
	dirs := make([]browseDirEntry, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if name == "." || name == ".." {
			continue
		}
		if strings.HasPrefix(name, ".") && !showHidden {
			continue
		}
		if mode == "form" && name == ".git" {
			continue
		}
		full := filepath.Join(target, name)
		isDir := e.IsDir()
		isSymlink := e.Type()&os.ModeSymlink != 0
		if !isDir && isSymlink {
			if info, statErr := os.Stat(full); statErr == nil && info.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		resolvedEntry := full
		if isSymlink {
			re, rerr := workspace.ResolveRoot(full)
			if rerr != nil {
				continue
			}
			if enforceRoots && !isInsideAnyRoot(roots, re) {
				continue
			}
			resolvedEntry = re
		}
		dirs = append(dirs, browseDirEntry{
			Name: name,
			Path: resolvedEntry,
		})
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})
	if len(dirs) > 200 {
		dirs = dirs[:200]
	}
	for i := range dirs {
		if reg, ok := regMap[dirs[i].Path]; ok {
			dirs[i].Registered = reg
		}
		dirs[i].Markers = dirProjectMarkers(dirs[i].Path)
	}

	parent := filepath.Dir(target)
	if parent == target {
		parent = ""
	}
	if enforceRoots {
		for _, root := range roots {
			if target == root {
				parent = ""
				break
			}
		}
	}
	homeInScope := resolvedHome != "" && (!enforceRoots || isInsideAnyRoot(roots, resolvedHome))
	respHome := home
	if resolvedHome != "" {
		respHome = resolvedHome
	}
	writeJSON(w, http.StatusOK, browseDirsResponse{
		Path:        target,
		Parent:      parent,
		Home:        respHome,
		HomeInScope: homeInScope,
		Scope:       scope,
		Roots:       roots,
		Dirs:        dirs,
	})
}

type workspaceMkdirRequest struct {
	Parent string `json:"parent"`
	Name   string `json:"name"`
	Scope  string `json:"scope,omitempty"`
}

// handleCreateWorkspaceDir creates one subfolder directly inside parent using
// non-recursive os.Mkdir. Admin-only via /workspaces/* route authorization.
func (u *UI) handleCreateWorkspaceDir(w http.ResponseWriter, r *http.Request) {
	var in workspaceMkdirRequest
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	name := strings.TrimSpace(in.Name)
	if err := validateNewFolderName(name); err != nil {
		writeErr(w, err)
		return
	}
	parent, err := workspace.ResolveRoot(in.Parent)
	if err != nil {
		writeErr(w, errStr("parent folder is invalid or does not exist"))
		return
	}
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	var roots []string
	if scope == "roots" {
		roots, _ = u.resolveConfiguredRoots()
		if len(roots) > 0 && !isInsideAnyRoot(roots, parent) {
			writeErr(w, errStr("parent folder is outside configured workspaceRoots"))
			return
		}
	}
	target := filepath.Join(parent, name)
	if linfo, lerr := os.Lstat(target); lerr == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			resolved, rerr := workspace.ResolveRoot(target)
			if rerr != nil {
				writeErr(w, errStr("path exists and is not a valid folder"))
				return
			}
			if scope == "roots" && len(roots) > 0 && !isInsideAnyRoot(roots, resolved) {
				writeErr(w, errStr("folder escapes configured workspaceRoots"))
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"path": resolved})
			return
		}
		if !linfo.IsDir() {
			writeErr(w, errStr("path exists and is not a folder"))
			return
		}
	} else if errors.Is(lerr, os.ErrNotExist) {
		if err := os.Mkdir(target, 0o755); err != nil {
			writeErr(w, errStr("cannot create folder; check parent permissions"))
			return
		}
	} else {
		writeErr(w, errStr("folder is not accessible"))
		return
	}
	resolved, err := workspace.ResolveRoot(target)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": resolved})
}

func (u *UI) handleSaveWorkspaceRoots(w http.ResponseWriter, r *http.Request) {
	editor, ok := u.workspaces.(WorkspaceRootsEditor)
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "workspaceRoots editing is not supported"})
		return
	}
	var in workspaceRootsRequest
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	list, err := editor.SaveRoots(in.WorkspaceRoots)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (u *UI) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	var in WorkspaceInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	list, err := u.workspaces.Save("", in)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, list)
}

func (u *UI) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request) {
	var in WorkspaceInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	list, err := u.workspaces.Save(r.PathValue("name"), in)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (u *UI) handleDeleteWorkspace(w http.ResponseWriter, r *http.Request) {
	list, err := u.workspaces.Delete(r.PathValue("name"))
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type activateRequest struct {
	StopProcesses bool `json:"stopProcesses"`
}

func (u *UI) handleActivateWorkspace(w http.ResponseWriter, r *http.Request) {
	var req activateRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := u.workspaces.Switch(r.Context(), r.PathValue("name"), req.StopProcesses)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	if res.StoppedProcesses == nil {
		res.StoppedProcesses = []string{}
	}
	writeJSON(w, http.StatusOK, res)
}

func writeWorkspaceErr(w http.ResponseWriter, err error) {
	var running *ProcessesRunningError
	switch {
	case errors.As(err, &running):
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":            err.Error(),
			"runningProcesses": running.Names,
		})
	case errors.Is(err, ErrWorkspaceNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrWorkspaceExists), errors.Is(err, workspace.ErrBusy):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	default:
		writeErr(w, err)
	}
}
