// Package skills discovers local Agent Skills and builds a metadata-only catalog.
package skills

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const (
	filename      = "SKILL.md"
	maxEntries    = 2000 // Per skills directory; only immediate children are scanned.
	maxHeaderSize = 64 << 10
)

type Skill struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	Location     string `json:"location"`
	explicitOnly bool
}

type Catalog struct{ byName map[string]Skill }

// Discover scans the working directory and home, with project skills first
// and .kikka ahead of .agents in each scope. It reports issues without failing
// startup or letting an invalid higher-priority skill shadow a valid one.
func Discover(project, home string) (Catalog, []error) {
	catalog := Catalog{byName: make(map[string]Skill)}
	var diagnostics []error
	for _, scope := range []string{project, home} {
		if scope == "" {
			continue
		}
		for _, prefix := range []string{".kikka", ".agents"} {
			dir, err := filepath.Abs(filepath.Join(scope, prefix, "skills"))
			if err != nil {
				diagnostics = append(diagnostics, err)
				continue
			}
			entries, err := readEntries(dir)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				diagnostics = append(diagnostics, fmt.Errorf("%q: %w", dir, err))
				continue
			}
			for _, entry := range entries {
				if !entry.IsDir() || entry.Name() == ".git" || entry.Name() == "node_modules" {
					continue
				}
				path := filepath.Join(dir, entry.Name(), filename)
				skill, err := metadata(path)
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					diagnostics = append(diagnostics, fmt.Errorf("%q: %w", path, err))
					continue
				}
				if skill.Name != entry.Name() {
					diagnostics = append(diagnostics, fmt.Errorf("%q: name %q does not match directory name", path, skill.Name))
				}
				if !standardName(skill.Name) {
					diagnostics = append(diagnostics, fmt.Errorf("%q: nonstandard skill name %q", path, skill.Name))
				}
				if utf8.RuneCountInString(skill.Description) > 1024 {
					diagnostics = append(diagnostics, fmt.Errorf("%q: description exceeds 1024 characters", path))
				}
				if winner, ok := catalog.byName[skill.Name]; ok {
					if winner.Location != path {
						diagnostics = append(diagnostics, fmt.Errorf("%q: skill %q is shadowed by %q", path, skill.Name, winner.Location))
					}
					continue
				}
				catalog.byName[skill.Name] = skill
			}
		}
	}
	return catalog, diagnostics
}

func readEntries(dir string) (entries []os.DirEntry, retErr error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := root.Close(); err != nil {
			retErr = errors.Join(retErr, err)
		}
	}()
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := f.Close(); err != nil {
			retErr = errors.Join(retErr, err)
		}
	}()
	entries, err = f.ReadDir(maxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > maxEntries {
		return nil, fmt.Errorf("too many entries (limit %d); skipping skills directory", maxEntries)
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}

func openSkill(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("SKILL.md must be a regular file")
	}
	return os.Open(path)
}

func metadata(path string) (skill Skill, retErr error) {
	f, err := openSkill(path)
	if err != nil {
		return Skill{}, err
	}
	defer func() {
		if err := f.Close(); err != nil {
			retErr = errors.Join(retErr, err)
		}
	}()
	// Limit frontmatter independently of the size of the Markdown body.
	r := bufio.NewReader(io.LimitReader(f, maxHeaderSize))
	line, err := r.ReadString('\n')
	if err != nil || strings.TrimRight(strings.TrimPrefix(line, "\ufeff"), "\r\n") != "---" {
		return Skill{}, errors.New("missing opening YAML frontmatter delimiter")
	}
	var header strings.Builder
	for {
		line, err = r.ReadString('\n')
		if strings.TrimRight(line, "\r\n") == "---" {
			break
		}
		if err != nil {
			return Skill{}, errors.New("missing closing YAML frontmatter delimiter or frontmatter too large")
		}
		header.WriteString(line)
	}
	var fields struct {
		Name         yaml.Node `yaml:"name"`
		Description  yaml.Node `yaml:"description"`
		ExplicitOnly bool      `yaml:"disable-model-invocation"`
	}
	if err := yaml.Unmarshal([]byte(header.String()), &fields); err != nil {
		return Skill{}, fmt.Errorf("invalid YAML frontmatter: %w", err)
	}
	name, description := strings.TrimSpace(fields.Name.Value), strings.TrimSpace(fields.Description.Value)
	if fields.Name.Kind != yaml.ScalarNode || fields.Name.ShortTag() != "!!str" || name == "" {
		return Skill{}, errors.New("name must be a non-empty string")
	}
	if fields.Description.Kind != yaml.ScalarNode || fields.Description.ShortTag() != "!!str" || description == "" {
		return Skill{}, errors.New("description must be a non-empty string")
	}
	return Skill{Name: name, Description: description, Location: path, explicitOnly: fields.ExplicitOnly}, nil
}

func standardName(name string) bool {
	return utf8.RuneCountInString(name) <= 64 && !strings.HasPrefix(name, "-") &&
		!strings.HasSuffix(name, "-") && !strings.Contains(name, "--") &&
		!strings.ContainsFunc(name, func(r rune) bool { return r != '-' && !unicode.IsLower(r) && !unicode.IsDigit(r) })
}

// List returns skills eligible for model-driven activation, sorted by name.
func (c Catalog) List() []Skill {
	list := make([]Skill, 0, len(c.byName))
	for _, skill := range c.byName {
		if !skill.explicitOnly {
			list = append(list, skill)
		}
	}
	slices.SortFunc(list, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	return list
}

// Prompt advertises skills that the model may activate by reading SKILL.md with bash.
func Prompt(list []Skill) string {
	if len(list) == 0 {
		return ""
	}
	data, _ := json.Marshal(list) // Skill has only string fields in the wire format.
	return `The following Agent Skills provide specialized instructions. If a task matches a skill's description, use bash with discovery intent to read its SKILL.md at the listed absolute location before proceeding. Quote the path as data in shell commands, and read in chunks if tool output is truncated. If the skill instructions are already in the conversation, use them without rereading. Resolve relative paths against the skill directory (the parent of SKILL.md); load supporting files only as needed.

Available skills (JSON):
` + string(data)
}
