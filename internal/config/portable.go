package config

import "strings"

// MergeOptions controls which machine-specific fields are preserved from the
// local config when importing a portable config bundle.
type MergeOptions struct {
	// KeepLocalAuth preserves Token, AdminPasswordHash, and ClientTokens from the local config.
	KeepLocalAuth bool
	// KeepLocalNetwork preserves Addr, PublicURL, and TrustedProxies from the
	// local config.
	KeepLocalNetwork bool
}

// StripWorkspaces returns a deep copy of c with all machine-bound workspace
// paths removed so it is safe to embed in a portable config bundle.
func StripWorkspaces(c Config) Config {
	out := cloneConfig(c)
	out.Root = ""
	out.Workspaces = nil
	out.WorkspaceRoots = nil
	return out
}

// MergePortable merges an imported portable Config onto local while always
// preserving local workspace paths (Root, Workspaces, WorkspaceRoots) and
// optionally preserving local auth and network fields.
func MergePortable(local, portable Config, opts MergeOptions) Config {
	out := cloneConfig(portable)
	loc := cloneConfig(local)

	// Always preserve local workspace bindings.
	out.Root = loc.Root
	out.Workspaces = loc.Workspaces
	out.WorkspaceRoots = loc.WorkspaceRoots

	if opts.KeepLocalAuth {
		out.Token = loc.Token
		out.AdminPasswordHash = loc.AdminPasswordHash
		out.ClientTokens = loc.ClientTokens
	}
	if opts.KeepLocalNetwork {
		out.Addr = loc.Addr
		out.PublicURL = loc.PublicURL
		out.TrustedProxies = loc.TrustedProxies
	}
	return out
}

// localOnlyEnvKeys are environment variable names bound to a live local
// session that must not be exported into a portable bundle.
var localOnlyEnvKeys = map[string]bool{
	"SSH_AUTH_SOCK": true,
}

// FilterPortableEnv removes machine-bound env entries (such as SSH_AUTH_SOCK)
// from a KEY=VALUE env file and returns warnings for values that look like
// absolute paths or NGODINGMCP_* overrides.
func FilterPortableEnv(raw string) (filtered string, skipped []string, warnings []string) {
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			out = append(out, line)
			continue
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			out = append(out, line)
			continue
		}
		key := strings.TrimSpace(trimmed[:eq])
		val := strings.TrimSpace(trimmed[eq+1:])
		if localOnlyEnvKeys[key] {
			skipped = append(skipped, "env:"+key)
			continue
		}
		if strings.HasPrefix(key, "NGODINGMCP_") {
			warnings = append(warnings, "env key "+key+" overrides config.json settings")
		}
		if unq := strings.Trim(val, `"'`); strings.HasPrefix(unq, "/") || strings.HasPrefix(unq, "~/") {
			warnings = append(warnings, "env key "+key+" appears to contain a host-specific path")
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), skipped, warnings
}
