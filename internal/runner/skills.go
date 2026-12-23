package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// checkTrustedSkillScript checks whether argv invokes a Python script residing
// inside <SkillsDir>/<skill>/scripts/*.py. When matched, it enforces the active
// tier (requiring build or ops) and validates argv[2:] with checkOutsidePaths so
// only the verified script path argv[1] is exempt from workspace confinement.
//
// Only the literal interpreter names "python3" and "python" are accepted so a
// workspace binary such as ./python3 cannot masquerade as the interpreter.
// Symlinks are resolved with filepath.EvalSymlinks on both SkillsDir and
// argv[1] so links escaping SkillsDir are rejected.
func (r *Runner) checkTrustedSkillScript(argv []string) (bool, error) {
	if r.skillsDir == "" || len(argv) < 2 {
		return false, nil
	}
	if argv[0] != "python3" && argv[0] != "python" {
		return false, nil
	}
	scriptArg := argv[1]
	if strings.HasPrefix(scriptArg, "-") || !filepath.IsAbs(scriptArg) {
		return false, nil
	}
	if !strings.HasSuffix(strings.ToLower(scriptArg), ".py") {
		return false, nil
	}

	skillsRoot, err := filepath.EvalSymlinks(r.skillsDir)
	if err != nil {
		return false, nil
	}
	scriptPath, err := filepath.EvalSymlinks(scriptArg)
	if err != nil {
		return false, nil
	}
	if pathOutside(skillsRoot, scriptPath) {
		return false, nil
	}
	if !strings.HasSuffix(strings.ToLower(scriptPath), ".py") {
		return false, nil
	}
	info, err := os.Stat(scriptPath)
	if err != nil || !info.Mode().IsRegular() {
		return false, nil
	}

	rel, err := filepath.Rel(skillsRoot, scriptPath)
	if err != nil {
		return false, nil
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 3 || parts[1] != "scripts" {
		return false, nil
	}
	skillName := parts[0]
	if skillName == "" || skillName == "." || skillName == ".." || strings.HasPrefix(skillName, ".") {
		return false, nil
	}
	if info, err := os.Stat(filepath.Join(skillsRoot, skillName, "SKILL.md")); err != nil || !info.Mode().IsRegular() {
		return false, nil
	}

	// Legacy mode without a tier keeps explicit allowlist-only behavior.
	if r.tier == "" {
		return false, nil
	}
	if r.tier == TierRead {
		return true, fmt.Errorf("%w: blocked: %q requires tier %q (active: %q)", ErrNotAllowed, FormatArgv(argv), TierBuild, r.tier)
	}

	if len(argv) > 2 {
		tail := make([]string, 0, len(argv)-1)
		tail = append(tail, argv[0])
		tail = append(tail, argv[2:]...)
		if err := r.checkOutsidePaths(tail); err != nil {
			return true, err
		}
	}
	return true, nil
}
