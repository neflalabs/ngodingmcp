package webui

import (
	"net/http"
	"ngodingmcp/internal/procman"
	"strings"
	"time"
)

func (u *UI) handleProcesses(w http.ResponseWriter, r *http.Request) {
	p := u.requestProcs(r)
	if p == nil {
		writeJSON(w, http.StatusOK, map[string]any{"processes": []procman.Info{}})
		return
	}
	procs := p.List()
	if procs == nil {
		procs = []procman.Info{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"processes": procs})
}

const maxGraceSeconds = 60

type stopProcessRequest struct {
	Wait         *bool `json:"wait"`
	GraceSeconds int   `json:"graceSeconds"`
}

func (r stopProcessRequest) graceDuration() time.Duration {
	g := r.GraceSeconds
	if g < 0 {
		g = 0
	} else if g > maxGraceSeconds {
		g = maxGraceSeconds
	}
	return time.Duration(g) * time.Second
}

func (u *UI) requireProcs(w http.ResponseWriter, r *http.Request) *procman.Manager {
	p := u.requestProcs(r)
	if p == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "process management is disabled (enable --allow-run)"})
		return nil
	}
	return p
}

func decodeStopProcessRequest(w http.ResponseWriter, r *http.Request) (stopProcessRequest, bool) {
	var req stopProcessRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeErr(w, err)
		return stopProcessRequest{}, false
	}
	return req, true
}

func (u *UI) handleStopProcess(w http.ResponseWriter, r *http.Request) {
	p := u.requireProcs(w, r)
	if p == nil {
		return
	}
	name := r.PathValue("name")
	if strings.TrimSpace(name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing process name"})
		return
	}
	req, ok := decodeStopProcessRequest(w, r)
	if !ok {
		return
	}
	grace := req.graceDuration()
	wait := req.Wait != nil && *req.Wait
	info, err := p.Stop(name, grace, wait)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// handleProcessLogs returns a process's output. Pass after=<nextSeq> from the
// previous response to receive only newer lines; tail limits the first read.
func (u *UI) handleProcessLogs(w http.ResponseWriter, r *http.Request) {
	p := u.requireProcs(w, r)
	if p == nil {
		return
	}
	name := r.PathValue("name")
	if strings.TrimSpace(name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "process name is required"})
		return
	}
	q := r.URL.Query()
	tail, err := queryInt(q.Get("tail"), 200)
	if err != nil || tail < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tail must be a non-negative integer"})
		return
	}
	if tail > maxLogTail {
		tail = maxLogTail
	}
	after, err := queryInt(q.Get("after"), 0)
	if err != nil || after < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "after must be a non-negative integer"})
		return
	}
	info, logs, err := p.Logs(name, tail, int64(after))
	if err != nil {
		writeErr(w, err)
		return
	}
	if logs.Lines == nil {
		logs.Lines = []procman.LogLine{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"process": info, "logs": logs})
}

func (u *UI) handleRestartProcess(w http.ResponseWriter, r *http.Request) {
	p := u.requireProcs(w, r)
	if p == nil {
		return
	}
	req, ok := decodeStopProcessRequest(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if strings.TrimSpace(name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "process name is required"})
		return
	}
	info, err := p.Restart(name, req.graceDuration())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (u *UI) handleStopAllProcesses(w http.ResponseWriter, r *http.Request) {
	p := u.requireProcs(w, r)
	if p == nil {
		return
	}
	req, ok := decodeStopProcessRequest(w, r)
	if !ok {
		return
	}
	grace := req.graceDuration()
	procs := p.StopAll(r.Context(), grace)
	if procs == nil {
		procs = []procman.Info{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"processes": procs})
}

func (u *UI) handleRemoveProcess(w http.ResponseWriter, r *http.Request) {
	p := u.requireProcs(w, r)
	if p == nil {
		return
	}
	name := r.PathValue("name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing process name"})
		return
	}
	if err := p.RemoveExited(name); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": name})
}

func (u *UI) handleClearExitedProcesses(w http.ResponseWriter, r *http.Request) {
	p := u.requireProcs(w, r)
	if p == nil {
		return
	}
	removed := p.ClearExited()
	writeJSON(w, http.StatusOK, map[string]int{"removed": removed})
}
