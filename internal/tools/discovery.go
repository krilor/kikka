package tools

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
)

const probeTimeout = 400 * time.Millisecond

var versionTools = []string{
	"bash", "python3", "jq", "yq", "diff", "git", "rg", "fd", "fdfind",
	"uv", "go", "node", "make", "just", "curl",
}

// DiscoverBashEnvironment reports the OS and a small selection of commands on
// PATH. Run it at startup in the same environment as the bash tool.
func DiscoverBashEnvironment(ctx context.Context) string {
	var wg sync.WaitGroup
	found := make([]string, len(versionTools))
	for i, name := range versionTools {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		wg.Go(func() {
			flag := "--version"
			if name == "go" {
				flag = "version"
			}
			found[i] = name // Still report presence if the version probe fails.
			if version := probeLine(ctx, path, flag); version != "" {
				found[i] += " (" + version + ")"
			}
		})
	}
	osName := runtime.GOOS
	switch runtime.GOOS {
	case "linux":
		if release := readOSRelease("/etc/os-release", "/usr/lib/os-release"); release != "" {
			osName = release
		}
	case "darwin":
		osName = "macOS"
		if release := probeLine(ctx, "/usr/bin/sw_vers", "-productVersion"); release != "" {
			osName += " " + release
		}
	}
	wg.Wait()

	var detected []string
	for _, tool := range found {
		if tool != "" {
			detected = append(detected, tool)
		}
	}
	if len(detected) == 0 {
		return "OS: " + osName + ". No sampled tools found on PATH."
	}
	return "OS: " + osName + ". Detected tools (non-exhaustive): " + strings.Join(detected, ", ") + "."
}

func readOSRelease(paths ...string) string {
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var pretty, name, version string
		for line := range strings.SplitSeq(string(data), "\n") {
			key, value, _ := strings.Cut(line, "=")
			value = strings.TrimSpace(value)
			if strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) && len(value) >= 2 {
				value = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`, "\\`", "`").Replace(value[1 : len(value)-1])
			} else if strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'") && len(value) >= 2 {
				value = value[1 : len(value)-1]
			}
			switch key {
			case "PRETTY_NAME":
				pretty = value
			case "NAME":
				name = value
			case "VERSION_ID":
				version = value
			}
		}
		if pretty == "" {
			pretty = name + " " + version
		}
		return compactLine(pretty)
	}
	return ""
}

func probeLine(ctx context.Context, path, arg string) string {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, arg)
	// Keep the probe from selecting and downloading a project Go toolchain.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GOTOOLCHAIN=local")
	killProcessGroupOnCancel(cmd)
	cmd.WaitDelay = probeTimeout
	var out probeOutput
	cmd.Stdout, cmd.Stderr = &out, &out // Some tools print their version to stderr.
	if err := cmd.Run(); err != nil {
		return ""
	}
	return compactLine(string(out))
}

const maxProbeOutput = 120

// Keep only enough output to describe a version, even if a probe misbehaves.
type probeOutput []byte

func (out *probeOutput) Write(p []byte) (int, error) {
	*out = append(*out, p[:min(len(p), maxProbeOutput-len(*out))]...)
	return len(p), nil
}

func compactLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, line[:min(len(line), maxProbeOutput)]))
}
