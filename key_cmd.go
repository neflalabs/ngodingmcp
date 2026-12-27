package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"ngodingmcp/internal/auth"
)

func runKeyCommand(args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errOut, "usage: ngodingmcp key <create|list|revoke> [flags]")
		return 2
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "create":
		return runKeyCreate(rest, out, errOut)
	case "list":
		return runKeyList(rest, out, errOut)
	case "revoke":
		return runKeyRevoke(rest, out, errOut)
	default:
		fmt.Fprintf(errOut, "unknown key subcommand %q (expected create, list, revoke)\n", sub)
		return 2
	}
}

func resolveKeysPath(flagPath string) (string, error) {
	if strings.TrimSpace(flagPath) != "" {
		return flagPath, nil
	}
	return auth.DefaultKeysPath()
}

func runKeyCreate(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("ngodingmcp key create", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var name, scopesStr, keysFile string
	var ttl time.Duration
	fs.StringVar(&name, "name", "", "human-readable key name")
	fs.StringVar(&scopesStr, "scopes", "workspace:read", "comma-separated scopes (workspace:read,workspace:write,workspace:run,workspace:admin)")
	fs.DurationVar(&ttl, "ttl", 0, "optional key lifetime (e.g. 720h; 0 = never expires)")
	fs.StringVar(&keysFile, "keys-file", "", "override keys.json path")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if ttl < 0 {
		fmt.Fprintln(errOut, "error: --ttl must not be negative")
		return 2
	}
	p, err := resolveKeysPath(keysFile)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	ks, err := auth.NewKeyStore(p)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	rawScopes := strings.FieldsFunc(scopesStr, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
	scopes := auth.ParseScopes(scopesStr)
	if len(scopes) == 0 {
		fmt.Fprintln(errOut, "error: at least one valid scope is required")
		return 2
	}
	var unknown []string
	for _, f := range rawScopes {
		if len(auth.ParseScopes(f)) == 0 {
			unknown = append(unknown, f)
		}
	}
	if len(unknown) > 0 {
		fmt.Fprintf(errOut, "error: unknown scope(s): %s\n", strings.Join(unknown, ", "))
		return 2
	}
	secret, rec, err := ks.Create(name, scopes, ttl)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "ID:     %s\nName:   %s\nScopes: %v\nSecret: %s\n", rec.ID, rec.Name, rec.Scopes, secret)
	if rec.ExpiresAt != nil {
		fmt.Fprintf(out, "Expires: %s\n", rec.ExpiresAt.Format(time.RFC3339))
	}
	fmt.Fprintln(out, "Save this secret now; it cannot be displayed again.")
	return 0
}

func runKeyList(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("ngodingmcp key list", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var keysFile string
	fs.StringVar(&keysFile, "keys-file", "", "override keys.json path")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	p, err := resolveKeysPath(keysFile)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	ks, err := auth.NewKeyStore(p)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	keys := ks.List()
	if len(keys) == 0 {
		fmt.Fprintln(out, "no API keys")
		return 0
	}
	for _, k := range keys {
		status := "active"
		if k.RevokedAt != nil {
			status = "revoked"
		} else if k.ExpiresAt != nil && !time.Now().Before(*k.ExpiresAt) {
			status = "expired"
		}
		fmt.Fprintf(out, "%s\t%s\t%s\t%v\t%s\n", k.ID, k.Prefix, k.Name, k.Scopes, status)
	}
	return 0
}

func runKeyRevoke(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("ngodingmcp key revoke", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var keysFile string
	fs.StringVar(&keysFile, "keys-file", "", "override keys.json path")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(errOut, "usage: ngodingmcp key revoke [--keys-file path] <id-or-prefix>")
		return 2
	}
	p, err := resolveKeysPath(keysFile)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	ks, err := auth.NewKeyStore(p)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	if err := ks.Revoke(fs.Arg(0)); err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "revoked %s\n", fs.Arg(0))
	return 0
}
