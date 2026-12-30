package procman

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func compileReady(expr string) (*regexp.Regexp, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, nil
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid wait_for_log regex: %w", err)
	}
	return re, nil
}

func (m *Manager) waitReady(ctx context.Context, p *Process, re *regexp.Regexp, port int, timeout time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	for {
		if !p.isRunning() {
			info := p.info()
			return fmt.Errorf("%w: %s exited with code %d before becoming ready", ErrNotReady, p.name, info.ExitCode)
		}
		logOK := re == nil || p.logs.Match(re)
		portOK := port == 0 || portOpenCtx(waitCtx, port)
		if logOK && portOK {
			return nil
		}
		if err := waitCtx.Err(); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("%w: %w (log matched: %t, port %d open: %t)",
					ErrNotReady, ctx.Err(), logOK, port, portOK)
			}
			return fmt.Errorf("%w after %s (log matched: %t, port %d open: %t)",
				ErrNotReady, timeout.Round(time.Millisecond), logOK, port, portOK)
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-waitCtx.Done():
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
		}
	}
}

func portOpen(port int) bool {
	return portOpenCtx(context.Background(), port)
}

func portOpenCtx(ctx context.Context, port int) bool {
	hosts := []string{"127.0.0.1", "::1"}
	d := net.Dialer{Timeout: 250 * time.Millisecond}
	for _, host := range hosts {
		if ctx.Err() != nil {
			return false
		}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}
