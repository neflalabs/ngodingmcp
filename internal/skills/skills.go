package skills

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var (
	ErrNotFound     = errors.New("skill not found")
	ErrInvalidSkill = errors.New("invalid skill name or path")
)

// Skill represents a discovered skill directory containing SKILL.md.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Dir         string `json:"-"`
	SkillPath   string `json:"-"`
	Body        string `json:"-"`
}

// DefaultDir returns ~/.config/ngodingmcp/skills, matching config.Path().
func DefaultDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", herr
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "ngodingmcp", "skills"), nil
}

const (
	maxSkillFileBytes   = 1 << 20
	maxFrontmatterBytes = 8 << 10
)

func readSkillFrontmatterLimited(path string) (name, description string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFrontmatterBytes))
	if err != nil {
		return "", "", err
	}
	name, description, _ = parseFrontmatter(string(data))
	return name, description, nil
}

func readSkillFileLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSkillFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxSkillFileBytes {
		return nil, fmt.Errorf("skill file exceeds %d bytes", maxSkillFileBytes)
	}
	return data, nil
}

// ListFromDir scans root for subdirectories containing SKILL.md.
// Missing directories return an empty slice without error.
func ListFromDir(root string) ([]Skill, error) {
	if strings.TrimSpace(root) == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var out []Skill
	for _, entry := range entries {
		name := entry.Name()
		if !isSafeSegment(name) {
			continue
		}
		skillDir := filepath.Join(root, name)
		isDir := entry.IsDir()
		if entry.Type()&os.ModeSymlink != 0 {
			fi, err := os.Stat(skillDir)
			if err != nil || !fi.IsDir() || ensureContained(root, skillDir) != nil {
				continue
			}
			isDir = true
		}
		if !isDir {
			continue
		}
		skillPath := filepath.Join(skillDir, "SKILL.md")
		if ensureContained(skillDir, skillPath) != nil {
			continue
		}
		metaName, desc, err := readSkillFrontmatterLimited(skillPath)
		if err != nil {
			continue
		}
		if metaName == "" {
			metaName = name
		}
		out = append(out, Skill{
			Name:        metaName,
			Description: desc,
			Dir:         skillDir,
			SkillPath:   skillPath,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ReadSkill loads SKILL.md for the given skill name under root.
func ReadSkill(root, name string) (Skill, error) {
	skillDir, err := resolveSkillDir(root, name)
	if err != nil {
		return Skill{}, err
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := ensureContained(skillDir, skillPath); err != nil {
		if errors.Is(err, ErrNotFound) {
			return Skill{}, ErrNotFound
		}
		return Skill{}, err
	}
	data, err := readSkillFileLimited(skillPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Skill{}, ErrNotFound
		}
		return Skill{}, err
	}
	metaName, desc, body := parseFrontmatter(string(data))
	if metaName == "" {
		metaName = name
	}
	return Skill{
		Name:        metaName,
		Description: desc,
		Dir:         skillDir,
		SkillPath:   skillPath,
		Body:        body,
	}, nil
}

// ReadFile safely reads a relative supporting file inside a skill directory.
func ReadFile(root, name, relPath string) (string, error) {
	skillDir, err := resolveSkillDir(root, name)
	if err != nil {
		return "", err
	}
	cleanedRel := filepath.Clean(filepath.FromSlash(relPath))
	if cleanedRel == "." || cleanedRel == "" || filepath.IsAbs(cleanedRel) || strings.HasPrefix(cleanedRel, ".."+string(filepath.Separator)) || cleanedRel == ".." {
		return "", ErrInvalidSkill
	}
	target := filepath.Join(skillDir, cleanedRel)
	if err := ensureContained(skillDir, target); err != nil {
		return "", err
	}
	data, err := readSkillFileLimited(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", err
	}
	return string(data), nil
}

// WriteFile atomically writes SKILL.md (when relPath is empty) or a supporting file inside a skill directory.
func WriteFile(root, name, relPath, content string) (string, error) {
	if int64(len(content)) > maxSkillFileBytes {
		return "", fmt.Errorf("skill file exceeds %d bytes", maxSkillFileBytes)
	}
	if strings.TrimSpace(root) == "" || !isSafeSegment(name) {
		return "", ErrInvalidSkill
	}
	cleanedRel := "SKILL.md"
	if strings.TrimSpace(relPath) != "" {
		cleanedRel = filepath.Clean(filepath.FromSlash(relPath))
		if cleanedRel == "." || cleanedRel == "" || filepath.IsAbs(cleanedRel) || strings.HasPrefix(cleanedRel, ".."+string(filepath.Separator)) || cleanedRel == ".." {
			return "", ErrInvalidSkill
		}
		for _, seg := range strings.Split(filepath.ToSlash(cleanedRel), "/") {
			if !isSafeSegment(seg) {
				return "", ErrInvalidSkill
			}
		}
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	if err := mkdirContained(root, name); err != nil {
		return "", err
	}
	skillDir := filepath.Join(root, name)
	if err := ensureContained(root, skillDir); err != nil {
		return "", err
	}
	parentRel := filepath.Dir(cleanedRel)
	parentDir := skillDir
	if parentRel != "." {
		if err := mkdirContained(skillDir, parentRel); err != nil {
			return "", err
		}
		parentDir = filepath.Join(skillDir, parentRel)
	}
	resolvedSkill, err := filepath.EvalSymlinks(skillDir)
	if err != nil {
		resolvedSkill = filepath.Clean(skillDir)
	}
	resolvedParent, err := filepath.EvalSymlinks(parentDir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(resolvedSkill, resolvedParent)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrInvalidSkill
	}
	target := filepath.Join(parentDir, filepath.Base(cleanedRel))
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", ErrInvalidSkill
	}
	tmp, err := os.CreateTemp(parentDir, ".skill-tmp-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	if err := ensureContained(skillDir, tmpPath); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	// Re-verify parent containment and target symlink status right before Rename
	// to narrow the TOCTOU window after CreateTemp.
	if err := ensureContained(root, parentDir); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		_ = os.Remove(tmpPath)
		return "", ErrInvalidSkill
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return filepath.ToSlash(cleanedRel), nil
}

// Delete removes a supporting file inside a skill directory, or the entire skill directory when relPath is empty.
func Delete(root, name, relPath string) error {
	skillDir, err := resolveSkillDir(root, name)
	if err != nil {
		return err
	}
	if strings.TrimSpace(relPath) == "" {
		return os.RemoveAll(skillDir)
	}
	cleanedRel := filepath.Clean(filepath.FromSlash(relPath))
	if cleanedRel == "." || cleanedRel == "" || filepath.IsAbs(cleanedRel) || strings.HasPrefix(cleanedRel, ".."+string(filepath.Separator)) || cleanedRel == ".." {
		return ErrInvalidSkill
	}
	target := filepath.Join(skillDir, cleanedRel)
	if err := ensureContained(skillDir, target); err != nil {
		return err
	}
	return os.Remove(target)
}

func resolveSkillDir(root, name string) (string, error) {
	if strings.TrimSpace(root) == "" || !isSafeSegment(name) {
		return "", ErrInvalidSkill
	}
	skillDir := filepath.Join(root, name)
	if err := ensureContained(root, skillDir); err != nil {
		return "", err
	}
	info, err := os.Stat(skillDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", err
	}
	if !info.IsDir() {
		return "", ErrNotFound
	}
	return skillDir, nil
}

// mkdirContained creates rel below base one component at a time, checking
// after each step that an existing symlink did not escape base. This prevents
// rejected paths from creating directories outside the sandbox first.
func mkdirContained(base, rel string) error {
	resolvedBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return err
	}
	cur := base
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return ErrInvalidSkill
		}
		next := filepath.Join(cur, seg)
		if _, err := os.Lstat(next); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.Mkdir(next, 0o755); err != nil {
				return err
			}
		}
		resolvedNext, err := filepath.EvalSymlinks(next)
		if err != nil {
			return err
		}
		relToBase, err := filepath.Rel(resolvedBase, resolvedNext)
		if err != nil || relToBase == ".." || strings.HasPrefix(relToBase, ".."+string(filepath.Separator)) {
			return ErrInvalidSkill
		}
		info, err := os.Stat(next)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return ErrInvalidSkill
		}
		cur = next
	}
	return nil
}

func ensureContained(base, target string) error {
	resolvedBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		resolvedBase = filepath.Clean(base)
	}
	resolvedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	rel, err := filepath.Rel(resolvedBase, resolvedTarget)
	if err != nil {
		return ErrInvalidSkill
	}
	if rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
		return ErrInvalidSkill
	}
	return nil
}

func isSafeSegment(s string) bool {
	if s == "" || s == "." || s == ".." || strings.TrimSpace(s) != s {
		return false
	}
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") {
		return false
	}
	if strings.ContainsAny(s, `/\`) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func parseFrontmatter(content string) (name, description, body string) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", "", content
	}
	rest := normalized[4:]
	var frontmatter string
	if idx := strings.Index(rest, "\n---\n"); idx >= 0 {
		frontmatter = rest[:idx]
		body = strings.TrimPrefix(rest[idx+5:], "\n")
	} else if strings.HasSuffix(rest, "\n---") {
		frontmatter = rest[:len(rest)-4]
		body = ""
	} else {
		return "", "", content
	}
	for _, line := range strings.Split(frontmatter, "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		line = strings.TrimSpace(line)
		if k, v, ok := strings.Cut(line, ":"); ok {
			key := strings.ToLower(strings.TrimSpace(k))
			val := strings.Trim(strings.TrimSpace(v), `"'`)
			switch key {
			case "name":
				name = val
			case "description":
				description = val
			}
		}
	}
	return name, description, body
}
