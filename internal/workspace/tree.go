package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ngodingmcp/internal/gitutil"
)

const (
	defaultTreeDepth   = 4
	defaultTreeEntries = 200
	maxTreeEntries     = 1000
)

// ProjectTree returns a compact indented directory tree under rel.
// In git repositories it uses `git ls-files --cached --others --exclude-standard`
// so .gitignore rules are honored; otherwise it falls back to walkFiltered.
func (w *Workspace) ProjectTree(rel string, maxDepth, maxEntries int) (string, error) {
	full, err := w.resolve(rel)
	if err != nil {
		return "", err
	}
	if maxDepth <= 0 {
		maxDepth = defaultTreeDepth
	}
	if maxEntries <= 0 {
		maxEntries = defaultTreeEntries
	}
	if maxEntries > maxTreeEntries {
		maxEntries = maxTreeEntries
	}

	paths, ok := w.gitTreePaths(full)
	if !ok {
		files, werr := w.walkFiltered(full, nil)
		if werr != nil {
			return "", werr
		}
		paths = make([]string, 0, len(files))
		for _, f := range files {
			if r, rerr := filepath.Rel(full, f); rerr == nil {
				paths = append(paths, filepath.ToSlash(r))
			}
		}
	}

	sort.Strings(paths)
	rootLabel := w.relPath(full)
	if rootLabel == "" {
		rootLabel = "."
	}
	return formatTree(rootLabel, paths, maxDepth, maxEntries), nil
}

const maxGitTreeOutputBytes = 4 << 20 // 4 MiB

type cappedWriter struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > c.limit {
		c.overflow = true
		return 0, errors.New("git ls-files output limit exceeded")
	}
	return c.buf.Write(p)
}

func (w *Workspace) gitTreePaths(dir string) ([]string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := gitutil.CheckLocalConfig(ctx, dir); err != nil {
		return nil, false
	}
	cmd := exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "-c", "core.quotepath=off", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = dir
	cmd.Env = append(gitutil.SanitizeEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	gitutil.Detach(cmd)
	var cw cappedWriter
	cw.limit = maxGitTreeOutputBytes
	cmd.Stdout = &cw
	if err := cmd.Run(); err != nil || cw.overflow {
		return nil, false
	}
	out := cw.buf.Bytes()
	parts := bytes.Split(out, []byte{0})
	paths := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		s := string(p)
		full := filepath.Join(dir, filepath.FromSlash(s))
		if w.blocked(full) {
			continue
		}
		if info, err := os.Lstat(full); err == nil && !info.IsDir() {
			if !w.walkFileSafe(full, fs.FileInfoToDirEntry(info)) {
				continue
			}
		}
		paths = append(paths, s)
	}
	return paths, true
}

type treeNode struct {
	name     string
	isDir    bool
	children map[string]*treeNode
}

func formatTree(rootLabel string, paths []string, maxDepth, maxEntries int) string {
	root := &treeNode{name: rootLabel, isDir: true, children: make(map[string]*treeNode)}
	for _, p := range paths {
		p = path.Clean(p)
		if p == "." || p == "" {
			continue
		}
		segs := strings.Split(p, "/")
		cur := root
		for i, seg := range segs {
			if i >= maxDepth {
				break
			}
			isDir := i < len(segs)-1
			child, exists := cur.children[seg]
			if !exists {
				child = &treeNode{name: seg, isDir: isDir}
				if isDir && i+1 < maxDepth {
					child.children = make(map[string]*treeNode)
				}
				cur.children[seg] = child
			}
			if !isDir || i+1 >= maxDepth {
				break
			}
			cur = child
		}
	}

	var b strings.Builder
	b.WriteString(rootLabel + "/\n")
	count := 0
	truncated := false
	var walk func(n *treeNode, depth int, indent string)
	walk = func(n *treeNode, depth int, indent string) {
		if truncated || depth > maxDepth {
			return
		}
		names := make([]string, 0, len(n.children))
		for k := range n.children {
			names = append(names, k)
		}
		sort.Slice(names, func(i, j int) bool {
			ci, cj := n.children[names[i]], n.children[names[j]]
			if ci.isDir != cj.isDir {
				return ci.isDir
			}
			return names[i] < names[j]
		})
		for _, name := range names {
			if count >= maxEntries {
				truncated = true
				return
			}
			child := n.children[name]
			count++
			if child.isDir {
				fmt.Fprintf(&b, "%s%s/\n", indent, child.name)
				if depth < maxDepth {
					walk(child, depth+1, indent+"  ")
				}
			} else {
				fmt.Fprintf(&b, "%s%s\n", indent, child.name)
			}
		}
	}
	walk(root, 1, "  ")
	if truncated {
		fmt.Fprintf(&b, "[truncated at %d entries]\n", maxEntries)
	}
	return b.String()
}
