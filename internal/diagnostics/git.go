package diagnostics

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type fileHash [sha256.Size]byte

type diskFile struct {
	exists bool
	hash   fileHash
	text   []byte
}

func language(path string) string {
	switch filepath.Base(path) {
	case "go.mod":
		return "go.mod"
	case "go.work":
		return "go.work"
	}
	if filepath.Ext(path) == ".go" {
		return "go"
	}
	return ""
}

func readFile(path string) (diskFile, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return diskFile{}, nil
	}
	if err != nil {
		return diskFile{}, err
	}
	text, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return diskFile{}, nil
	}
	if err != nil {
		return diskFile{}, err
	}
	return diskFile{true, sha256.Sum256(text), text}, nil
}

// Porcelain v1 always names paths relative to the repository root, even
// when the pathspec limits the output to the current directory.
func unstagedNames(status []byte, prefix string) []string {
	var paths []string
	for entry := range bytes.SplitSeq(status, []byte{0}) {
		// Git was called with --no-renames, so each record has one path.
		if len(entry) < 4 || entry[1] == ' ' {
			continue
		}
		path, ok := strings.CutPrefix(string(entry[3:]), prefix)
		if ok && language(path) != "" && filepath.IsLocal(path) {
			paths = append(paths, path)
		}
	}
	return paths
}

func snapshot(ctx context.Context, root string, keepText bool) (map[string]diskFile, error) {
	git := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		return cmd.Output()
	}
	prefix, err := git("rev-parse", "--show-prefix")
	if err != nil {
		return nil, fmt.Errorf("git rev-parse: %w", err)
	}
	status, err := git("status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--", ".")
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	files := make(map[string]diskFile)
	for _, name := range unstagedNames(status, strings.TrimSuffix(string(prefix), "\n")) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := readFile(filepath.Join(root, name))
		if err != nil {
			return nil, err
		}
		if !keepText {
			file.text = nil
		}
		files[name] = file
	}
	return files, nil
}

// Re-read dirty paths that disappeared from status: an edit may have restored
// a file to its index contents (or staged it) without deleting it.
func changes(ctx context.Context, root string, before, after map[string]diskFile) (map[string]diskFile, error) {
	changed := make(map[string]diskFile)
	for name, file := range after {
		old, wasDirty := before[name]
		if !wasDirty || file.exists != old.exists || file.hash != old.hash {
			changed[name] = file
		}
	}
	for name, old := range before {
		if _, ok := after[name]; ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := readFile(filepath.Join(root, name))
		if err != nil {
			return nil, err
		}
		if file.exists != old.exists || file.hash != old.hash {
			changed[name] = file
		}
	}
	return changed, nil
}
