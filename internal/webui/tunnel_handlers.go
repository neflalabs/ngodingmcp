package webui

import (
	"context"
	"errors"
	"net/http"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/tunnel"
)

// TunnelController adapts the optional Quick Tunnel manager for Web UI handlers.
type TunnelController interface {
	Status() tunnel.Status
	Start() (tunnel.Status, error)
	Stop() error
	DownloadBinary(ctx context.Context) (tunnel.Status, error)
	DeleteBinary() (tunnel.Status, error)
	CheckLatest(ctx context.Context) (tunnel.Status, error)
	Warnings() []string
}

func (u *UI) addTunnelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /tunnel", u.handleGetTunnel)
	mux.HandleFunc("POST /tunnel/start", u.handleStartTunnel)
	mux.HandleFunc("POST /tunnel/stop", u.handleStopTunnel)
	mux.HandleFunc("POST /tunnel/binary/check", u.handleCheckTunnelBinary)
	mux.HandleFunc("POST /tunnel/binary/download", u.handleDownloadTunnelBinary)
	mux.HandleFunc("DELETE /tunnel/binary", u.handleDeleteTunnelBinary)
}

func (u *UI) requireTunnelSession(w http.ResponseWriter, r *http.Request) bool {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok || p.Method != "ui_session" {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "quick tunnel controls require an active Web UI session",
		})
		return false
	}
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "forbidden: cross-origin request",
		})
		return false
	}
	return true
}

func (u *UI) tunnelStatusWithWarnings(st tunnel.Status) tunnel.Status {
	if u.tunnel == nil {
		st.Available = false
		if st.State == "" {
			st.State = tunnel.StateStopped
		}
		return st
	}
	if st.State == "" {
		st.State = tunnel.StateStopped
	}
	extra := u.tunnel.Warnings()
	if len(extra) > 0 {
		seen := make(map[string]struct{}, len(st.Warnings)+len(extra))
		out := make([]string, 0, len(st.Warnings)+len(extra))
		for _, w := range st.Warnings {
			if w == "" {
				continue
			}
			if _, ok := seen[w]; !ok {
				seen[w] = struct{}{}
				out = append(out, w)
			}
		}
		for _, w := range extra {
			if w == "" {
				continue
			}
			if _, ok := seen[w]; !ok {
				seen[w] = struct{}{}
				out = append(out, w)
			}
		}
		st.Warnings = out
	}
	return st
}

func (u *UI) handleGetTunnel(w http.ResponseWriter, r *http.Request) {
	if !u.requireTunnelSession(w, r) {
		return
	}
	if u.tunnel == nil {
		writeJSON(w, http.StatusOK, tunnel.Status{
			Available: false,
			State:     tunnel.StateStopped,
		})
		return
	}
	writeJSON(w, http.StatusOK, u.tunnelStatusWithWarnings(u.tunnel.Status()))
}

func (u *UI) handleStartTunnel(w http.ResponseWriter, r *http.Request) {
	if !u.requireTunnelSession(w, r) {
		return
	}
	if u.tunnel == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "quick tunnel is not configured",
		})
		return
	}
	if u.NeedsOnboarding() {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "quick tunnel is disabled until first-run onboarding is completed",
		})
		return
	}
	st, err := u.tunnel.Start()
	if err != nil {
		switch {
		case errors.Is(err, tunnel.ErrBinaryNotFound):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		case errors.Is(err, tunnel.ErrAlreadyRunning):
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		default:
			if u.logger != nil {
				u.logger.Warn("quick tunnel start failed", "err", err)
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}
	writeJSON(w, http.StatusOK, u.tunnelStatusWithWarnings(st))
}

func (u *UI) handleStopTunnel(w http.ResponseWriter, r *http.Request) {
	if !u.requireTunnelSession(w, r) {
		return
	}
	if u.tunnel == nil {
		writeJSON(w, http.StatusOK, tunnel.Status{
			Available: false,
			State:     tunnel.StateStopped,
		})
		return
	}
	if err := u.tunnel.Stop(); err != nil {
		if u.logger != nil {
			u.logger.Warn("quick tunnel stop failed", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, u.tunnelStatusWithWarnings(u.tunnel.Status()))
}

func (u *UI) handleDownloadTunnelBinary(w http.ResponseWriter, r *http.Request) {
	if !u.requireTunnelSession(w, r) {
		return
	}
	if u.tunnel == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "quick tunnel is not configured",
		})
		return
	}
	st, err := u.tunnel.DownloadBinary(r.Context())
	if err != nil {
		switch {
		case errors.Is(err, tunnel.ErrAlreadyRunning):
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		case errors.Is(err, tunnel.ErrUnsupportedPlatform):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		default:
			if u.logger != nil {
				u.logger.Warn("managed cloudflared download failed", "err", err)
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}
	writeJSON(w, http.StatusOK, u.tunnelStatusWithWarnings(st))
}

func (u *UI) handleDeleteTunnelBinary(w http.ResponseWriter, r *http.Request) {
	if !u.requireTunnelSession(w, r) {
		return
	}
	if u.tunnel == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "quick tunnel is not configured",
		})
		return
	}
	st, err := u.tunnel.DeleteBinary()
	if err != nil {
		switch {
		case errors.Is(err, tunnel.ErrAlreadyRunning):
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		case errors.Is(err, tunnel.ErrNotManaged):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		default:
			if u.logger != nil {
				u.logger.Warn("managed cloudflared delete failed", "err", err)
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}
	writeJSON(w, http.StatusOK, u.tunnelStatusWithWarnings(st))
}

func (u *UI) handleCheckTunnelBinary(w http.ResponseWriter, r *http.Request) {
	if !u.requireTunnelSession(w, r) {
		return
	}
	if u.tunnel == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "quick tunnel is not configured",
		})
		return
	}
	st, err := u.tunnel.CheckLatest(r.Context())
	if err != nil {
		var rl *tunnel.ErrCheckRateLimited
		if errors.As(err, &rl) {
			retrySec := int(rl.RetryAfter.Round(time.Second) / time.Second)
			if retrySec < 1 {
				retrySec = 1
			}
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error":         rl.Error(),
				"retryAfterSec": retrySec,
				"status":        u.tunnelStatusWithWarnings(st),
			})
			return
		}
		if errors.Is(err, tunnel.ErrUnsupportedPlatform) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, u.tunnelStatusWithWarnings(st))
}
