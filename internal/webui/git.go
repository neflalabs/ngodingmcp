package webui

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ngodingmcp/internal/gitread"
)

const (
	defaultGitLogLimit = 50
	maxGitLogLimit     = 200
)

func (u *UI) addGitRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /git/status", u.handleGitStatus)
	mux.HandleFunc("GET /git/log", u.handleGitLog)
	mux.HandleFunc("GET /git/show/{ref}", u.handleGitShow)
	mux.HandleFunc("GET /git/diff", u.handleGitDiff)
}

func (u *UI) requestGit(r *http.Request) *gitread.Git {
	return gitread.New(u.requestWS(r))
}

func writeGitError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gitread.ErrNotRepo):
		writeJSON(w, http.StatusOK, map[string]any{"isRepo": false, "reason": "not_repo"})
	case errors.Is(err, gitread.ErrNoGit):
		writeJSON(w, http.StatusOK, map[string]any{"isRepo": false, "reason": "no_git"})
	default:
		writeErr(w, err)
	}
}

func (u *UI) handleGitStatus(w http.ResponseWriter, r *http.Request) {
	sum, err := u.requestGit(r).StatusSummary(r.Context())
	if err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (u *UI) handleGitLog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryInt(q.Get("limit"), defaultGitLogLimit)
	if err != nil || limit < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid limit"})
		return
	}
	if limit > maxGitLogLimit {
		limit = maxGitLogLimit
	}
	path := strings.TrimSpace(q.Get("path"))

	entries, truncated, err := u.requestGit(r).LogEntries(r.Context(), gitread.LogOptions{
		Path:  path,
		Limit: limit,
		Body:  q.Get("body") == "true" || q.Get("body") == "1",
	})
	if err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"isRepo":    true,
		"entries":   entries,
		"truncated": truncated,
	})
}

func (u *UI) handleGitShow(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.PathValue("ref"))
	if ref == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing ref"})
		return
	}
	relPath := strings.TrimSpace(r.URL.Query().Get("path"))

	show, err := u.requestGit(r).Show(r.Context(), ref, relPath)
	if err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"isRepo":    true,
		"commit":    show.Commit,
		"files":     show.Files,
		"diff":      show.Diff,
		"truncated": show.Truncated,
	})
}

func (u *UI) handleGitDiff(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	stagedRaw := strings.TrimSpace(q.Get("staged"))
	staged := false
	if stagedRaw != "" {
		b, err := strconv.ParseBool(stagedRaw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid staged flag"})
			return
		}
		staged = b
	}
	relPath := strings.TrimSpace(q.Get("path"))

	res, err := u.requestGit(r).Diff(r.Context(), gitread.DiffOptions{
		Path:   relPath,
		Staged: staged,
		Stat:   q.Get("stat") == "true" || q.Get("stat") == "1",
	})
	if err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"isRepo":    true,
		"diff":      res.Output,
		"truncated": res.Truncated,
	})
}
