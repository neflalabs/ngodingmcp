package webui

import (
	"fmt"
	"math"
	"net/http"
	"time"

	"ngodingmcp/internal/audit"
	"ngodingmcp/internal/auth"
)

type yoloStatusResponse struct {
	Active           bool       `json:"active"`
	ExpiresAt        *time.Time `json:"expiresAt,omitempty"`
	RemainingSeconds int        `json:"remainingSeconds"`
	PrevTier         string     `json:"prevTier"`
	Available        bool       `json:"available"`
}

type yoloEnableRequest struct {
	DurationMinutes int    `json:"durationMinutes"`
	Token           string `json:"token"`
}

func (u *UI) yoloPayload(r *http.Request) yoloStatusResponse {
	if u.runner == nil {
		return yoloStatusResponse{Available: false}
	}
	prevTier := string(u.runner.Tier())
	if prevTier == "" {
		prevTier = "ops"
	}
	active, exp := u.runner.YoloStatus()

	u.yoloMu.Lock()
	expired := u.yoloWasActive && !active
	u.yoloWasActive = active
	u.yoloMu.Unlock()

	if expired {
		u.recordYoloAudit("yolo_expired", r, "ok", "")
	}

	resp := yoloStatusResponse{
		Active:    active,
		PrevTier:  prevTier,
		Available: true,
	}
	if active {
		t := exp.UTC()
		resp.ExpiresAt = &t
		rem := int(math.Ceil(time.Until(exp).Seconds()))
		if rem < 0 {
			rem = 0
		}
		resp.RemainingSeconds = rem
	}
	return resp
}

func (u *UI) recordYoloAudit(event string, r *http.Request, result, errMsg string) {
	if u.audit == nil {
		return
	}
	var principalID, authMethod string
	authMethod = "webui_reauth"
	if r != nil {
		principalID = u.clientIP(r)
		if p, ok := auth.PrincipalFrom(r.Context()); ok {
			if p.ID != "" {
				principalID = p.ID + "@" + principalID
			}
			if p.Method != "" {
				authMethod = p.Method + "+webui_reauth"
			}
		}
	}
	_ = u.audit.Record(audit.Entry{
		PrincipalID: principalID,
		AuthMethod:  authMethod,
		Tool:        event,
		Yolo:        event == "yolo_enabled",
		Result:      result,
		Error:       errMsg,
	})
}

func (u *UI) handleGetYolo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, u.yoloPayload(r))
}

func (u *UI) handleEnableYolo(w http.ResponseWriter, r *http.Request) {
	if u.runner == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "command runner is not enabled"})
		return
	}
	var in yoloEnableRequest
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	dur := time.Duration(in.DurationMinutes) * time.Minute
	switch in.DurationMinutes {
	case 5, 10, 15, 20:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "durationMinutes must be 5, 10, 15, or 20"})
		return
	}

	key := "yolo:" + throttleKey(u.clientIP(r))
	switch u.verifyTokenWithThrottle(key, in.Token) {
	case tokenCheckThrottled:
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed attempts; try again in a minute"})
		return
	case tokenCheckInvalid:
		u.recordYoloAudit("yolo_enabled", r, "error", "invalid admin password")
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid admin password"})
		return
	}

	if err := u.runner.EnableYolo(dur); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	u.yoloMu.Lock()
	if u.yoloTimer != nil {
		u.yoloTimer.Stop()
	}
	u.yoloWasActive = true
	var timer *time.Timer
	timer = time.AfterFunc(dur, func() {
		if u.runner == nil {
			return
		}
		active, until := u.runner.YoloStatus()
		u.yoloMu.Lock()
		if u.yoloTimer != timer {
			u.yoloMu.Unlock()
			return
		}
		expired := u.yoloWasActive && !active
		if expired {
			u.yoloWasActive = false
			u.yoloTimer = nil
		} else if u.yoloWasActive && active {
			wait := time.Until(until)
			if wait <= 0 {
				wait = 50 * time.Millisecond
			}
			timer.Reset(wait)
		}
		u.yoloMu.Unlock()
		if expired {
			u.recordYoloAudit("yolo_expired", nil, "ok", "timer")
		}
	})
	u.yoloTimer = timer
	u.yoloMu.Unlock()

	u.recordYoloAudit("yolo_enabled", r, "ok", fmt.Sprintf("duration=%dm", in.DurationMinutes))
	if u.logger != nil {
		u.logger.Warn("yolo mode enabled", "duration_minutes", in.DurationMinutes, "ip", u.clientIP(r))
	}
	writeJSON(w, http.StatusOK, u.yoloPayload(r))
}

func (u *UI) handleDisableYolo(w http.ResponseWriter, r *http.Request) {
	if u.runner == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "command runner is not enabled"})
		return
	}
	u.runner.DisableYolo()

	u.yoloMu.Lock()
	if u.yoloTimer != nil {
		u.yoloTimer.Stop()
		u.yoloTimer = nil
	}
	u.yoloWasActive = false
	u.yoloMu.Unlock()

	u.recordYoloAudit("yolo_disabled", r, "ok", "")
	if u.logger != nil {
		u.logger.Info("yolo mode disabled", "ip", u.clientIP(r))
	}
	writeJSON(w, http.StatusOK, u.yoloPayload(r))
}
