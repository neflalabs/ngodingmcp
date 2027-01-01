package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/config"
	"ngodingmcp/internal/store"
)

const passwordUsage = `usage: ngodingmcp password <set|reset> [flags]

Manage the dedicated Web UI Admin Password (stored as PBKDF2-HMAC-SHA256 hash
in config.json). Machine access (/mcp) uses API keys or client tokens instead.

Subcommands:
  set [--stdin]    Set or replace the admin password (8-128 characters, spaces allowed)
  reset [--stdin]  Reset the admin password and revoke all saved Web UI sessions
`

func runPasswordCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, passwordUsage)
		return 2
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	if sub == "-h" || sub == "--help" || sub == "help" {
		fmt.Fprint(stdout, passwordUsage)
		return 0
	}
	if sub != "set" && sub != "reset" {
		fmt.Fprintf(stderr, "error: unknown password subcommand %q\n\n%s", args[0], passwordUsage)
		return 2
	}

	fs := flag.NewFlagSet("password "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	useStdin := fs.Bool("stdin", false, "read password from stdin (one line, trailing newline stripped)")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	var plain string
	var err error
	if *useStdin {
		plain, err = readPasswordLine(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "error: read password: %v\n", err)
			return 1
		}
	} else {
		f, ok := stdin.(*os.File)
		if !ok {
			fmt.Fprintln(stderr, "error: pass --stdin when reading from a non-interactive input")
			return 2
		}
		plain, err = promptPasswordNoEcho(f, stderr, "New admin password: ")
		if err != nil {
			fmt.Fprintf(stderr, "error: read password: %v\n", err)
			return 1
		}
		confirm, err := promptPasswordNoEcho(f, stderr, "Confirm password: ")
		if err != nil {
			fmt.Fprintf(stderr, "error: read confirmation: %v\n", err)
			return 1
		}
		if plain != confirm {
			fmt.Fprintln(stderr, "error: passwords do not match")
			return 1
		}
	}

	if err := auth.ValidatePassword(plain); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	hash, err := auth.HashPassword(plain)
	if err != nil {
		fmt.Fprintf(stderr, "error: hash password: %v\n", err)
		return 1
	}

	onboarded := true
	if err := config.Update(func(c *config.Config) {
		c.AdminPasswordHash = hash
		if c.Onboarded == nil || !*c.Onboarded {
			c.Onboarded = &onboarded
		}
	}); err != nil {
		fmt.Fprintf(stderr, "error: save config: %v\n", err)
		return 1
	}

	if sub == "reset" {
		if cfgPath, cerr := config.Path(); cerr == nil {
			sessPath := filepath.Join(filepath.Dir(cfgPath), "ui-sessions.json")
			if rerr := os.Remove(sessPath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				fmt.Fprintf(stderr, "warning: could not remove %s: %v\n", sessPath, rerr)
			}
		}
		if dbPath := strings.TrimSpace(os.Getenv("NGODINGMCP_DB_PATH")); !strings.EqualFold(dbPath, "off") {
			if dbPath == "" {
				if p, perr := store.DefaultDBPath(); perr == nil {
					dbPath = p
				}
			}
			if dbPath != "" {
				if _, statErr := os.Stat(dbPath); statErr == nil {
					if st, serr := store.Open(dbPath); serr == nil {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						if derr := st.DeleteUISessionsExcept(ctx, ""); derr != nil {
							fmt.Fprintf(stderr, "warning: could not clear ui_sessions in %s: %v\n", dbPath, derr)
						}
						cancel()
						_ = st.Close()
					} else {
						fmt.Fprintf(stderr, "warning: could not open %s to clear sessions: %v\n", dbPath, serr)
					}
				}
			}
		}
		fmt.Fprintln(stdout, "Admin password reset and saved Web UI sessions cleared.")
		fmt.Fprintln(stdout, "If the daemon is running, run `ngodingmcp restart` to drop in-memory sessions.")
		return 0
	}

	fmt.Fprintln(stdout, "Admin password updated.")
	return 0
}

func readPasswordLine(r io.Reader) (string, error) {
	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	line = strings.TrimSuffix(line, "\n")
	line = strings.TrimSuffix(line, "\r")
	return line, nil
}
