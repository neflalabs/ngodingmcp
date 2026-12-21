package workspace

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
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

func (w *Workspace) gitTreePaths(dir string) ([]string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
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
			isDir := i < len(segs)-1
			child, exists := cur.children[seg]
			if !exists {
				child = &treeNode{name: seg, isDir: isDir}
				if isDir {
					child.children = make(map[string]*treeNode)
				}
				cur.children[seg] = child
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
