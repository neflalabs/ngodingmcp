package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"ngodingmcp/internal/auth"
	"ngodingmcp/internal/store"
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

type cliStoreKeySink struct {
	db *store.Store
}

func (s *cliStoreKeySink) Insert(rec auth.APIKey) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	scopes := make([]string, len(rec.Scopes))
	for i, sc := range rec.Scopes {
		scopes[i] = string(sc)
	}
	return s.db.InsertAPIKey(ctx, store.APIKeyRecord{
		ID:        rec.ID,
		Name:      rec.Name,
		Prefix:    rec.Prefix,
		KeyHash:   rec.Hash,
		Scopes:    scopes,
		CreatedAt: rec.CreatedAt,
		ExpiresAt: rec.ExpiresAt,
		RevokedAt: rec.RevokedAt,
	})
}

func (s *cliStoreKeySink) List() ([]auth.APIKey, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	recs, err := s.db.ListAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]auth.APIKey, len(recs))
	for i, r := range recs {
		scopes := make([]auth.Scope, len(r.Scopes))
		for j, sc := range r.Scopes {
			scopes[j] = auth.Scope(sc)
		}
		out[i] = auth.APIKey{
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
	return out, nil
}

func (s *cliStoreKeySink) Revoke(idOrPrefix string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.db.RevokeAPIKey(ctx, idOrPrefix)
}

func openCLIKeyStore(flagPath string) (*auth.KeyStore, func(), error) {
	if strings.TrimSpace(flagPath) == "" && !strings.EqualFold(strings.TrimSpace(os.Getenv("NGODINGMCP_DB_PATH")), "off") {
		dbPath := strings.TrimSpace(os.Getenv("NGODINGMCP_DB_PATH"))
		if dbPath == "" {
			if p, err := store.DefaultDBPath(); err == nil {
				dbPath = p
			}
		}
		if dbPath != "" {
			st, err := store.Open(dbPath)
			if err != nil {
				return nil, func() {}, err
			}
			// One-shot idempotent import of legacy keys.json if not yet migrated.
			if kp, kerr := auth.DefaultKeysPath(); kerr == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				done, derr := st.HasImportMarker(ctx, "legacy_keys_json")
				if derr != nil {
					cancel()
					_ = st.Close()
					return nil, func() {}, fmt.Errorf("check legacy api_keys import marker: %w", derr)
				}
				if !done {
					legacy, lerr := auth.LoadLegacyKeysFile(kp)
					if lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
						cancel()
						_ = st.Close()
						return nil, func() {}, fmt.Errorf("load legacy keys.json: %w", lerr)
					}
					if lerr == nil {
						recs := make([]store.APIKeyRecord, len(legacy))
						for i, k := range legacy {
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
						if ierr := st.ImportAPIKeysAtomic(ctx, "legacy_keys_json", recs); ierr != nil {
							cancel()
							_ = st.Close()
							return nil, func() {}, fmt.Errorf("import legacy keys.json into SQLite: %w", ierr)
						}
					}
				}
				cancel()
			}
			return auth.NewKeyStoreWithSink(&cliStoreKeySink{db: st}), func() { _ = st.Close() }, nil
		}
	}
	p, err := resolveKeysPath(flagPath)
	if err != nil {
		return nil, func() {}, err
	}
	ks, err := auth.NewKeyStore(p)
	if err != nil {
		return nil, func() {}, err
	}
	return ks, func() {}, nil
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
	ks, cleanup, err := openCLIKeyStore(keysFile)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	defer cleanup()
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
	ks, cleanup, err := openCLIKeyStore(keysFile)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	defer cleanup()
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
	ks, cleanup, err := openCLIKeyStore(keysFile)
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	defer cleanup()
	if err := ks.Revoke(fs.Arg(0)); err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "revoked %s\n", fs.Arg(0))
	return 0
}
