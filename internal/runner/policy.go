package runner

// DefaultPrefixes and DefaultExact form the built-in run_command policy used
// when the feature is enabled without an explicit allowlist. They are kept in
// code (not in the workspace) so an agent cannot widen its own permissions.
//
// Prefix entries accept additional arguments; exact entries must match argv
// character for character. "ngodingmcp restart" (RestartCommand) is not run
// as a program; see Runner.Run and internal/selfrestart.
var (
	DefaultPrefixes = []string{
		"go build",
		"go test",
		"go vet",
		"gofmt -l",
		"staticcheck",
		"node",
		"git status",
		"git diff",
		"git log",
		"make build",
		"make test",
		"make check",
		"docker ps",
		"docker logs",
		"docker images",
		"docker info",
		"docker version",
		"docker compose ps",
		"docker compose logs",
		"docker compose up",
		"docker compose down",
		"docker compose start",
		"docker compose stop",
		"docker compose restart",
		"docker compose build",
		"docker compose config",
	}
	DefaultExact = []string{
		"bun init -y",
		"bun install",
		"bun install --frozen-lockfile",
		"bun test",
		"bun run build",
		"bun run dev",
		"npm init -y",
		"npm install",
		"npm ci",
		"npm test",
		"npm run build",
		"npm run dev",
		"pnpm install",
		"pnpm install --frozen-lockfile",
		"pnpm test",
		"pnpm run build",
		"pnpm run dev",
		"pnpm run dev:hybrid",
		"make taskdev-validate",
		"make taskdev-sync",
		"make taskdev-next",
		RestartCommand,
	}
)

// DefaultPolicy returns copies of the built-in allowlists.
func DefaultPolicy() (prefix, exact []string) {
	prefix = append([]string(nil), DefaultPrefixes...)
	exact = append([]string(nil), DefaultExact...)
	return prefix, exact
}
