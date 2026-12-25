package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAgents(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".AGENTS.md")
	if got, err := loadAgents(dir); got != "" || err != nil {
		t.Fatalf("missing file: got %q, %v", got, err)
	}
	for _, tc := range []struct{ contents, want string }{
		{" \n\t", ""},
		{"# Project rules\n\n- Run tests.\n", "# Project rules\n\n- Run tests.\n"},
	} {
		if err := os.WriteFile(path, []byte(tc.contents), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := loadAgents(dir); got != tc.want || err != nil {
			t.Fatalf("got %q, %v; want %q, nil", got, err, tc.want)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAgents(dir); err == nil {
		t.Fatal("expected an error reading a directory as .AGENTS.md")
	}
}

func TestResumeCommand(t *testing.T) {
	for _, tt := range []struct {
		executable, launcher, summaryModel, want string
		noSandbox, noProjectSkills               bool
	}{
		{"./kikka", "", "", "./kikka --resume ID", false, false},
		{"/tmp/go-build/exe/kikka", "just", "", "just run --resume ID", false, false},
		{"./it's kikka", "", "", `'./it'"'"'s kikka' --resume ID`, false, false},
		{"./kikka", "", "", "./kikka --resume ID --no-sandbox", true, false},
		{"/tmp/go-build/exe/kikka", "just", "local-model", "just run --resume ID --summary-model=local-model", false, false},
		{"./kikka", "", "local model", "./kikka --resume ID --summary-model='local model'", false, false},
		{"./kikka", "just", "", "just run --resume ID --no-project-skills", false, true},
	} {
		if got := resumeCommand(tt.executable, tt.launcher, "ID", tt.noSandbox, tt.summaryModel, tt.noProjectSkills); got != tt.want {
			t.Errorf("resumeCommand(%q, %q, ID, %t, %q, %t) = %q; want %q", tt.executable, tt.launcher, tt.noSandbox, tt.summaryModel, tt.noProjectSkills, got, tt.want)
		}
	}
}

func TestDetectPrekConfig(t *testing.T) {
	for _, tc := range []struct {
		name, config, want   string
		installed, directory bool
	}{
		{name: "no prek", config: ".pre-commit-config.yaml"},
		{name: "no config", installed: true},
		{name: "config is a directory", installed: true, config: ".pre-commit-config.yaml", directory: true},
		{name: "yaml config", installed: true, config: ".pre-commit-config.yaml", want: ".pre-commit-config.yaml"},
		{name: "yml config", installed: true, config: ".pre-commit-config.yml", want: ".pre-commit-config.yml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, dir := t.TempDir(), t.TempDir()
			t.Setenv("PATH", bin)
			if tc.installed {
				if err := os.WriteFile(filepath.Join(bin, "prek"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.config != "" {
				path := filepath.Join(dir, tc.config)
				var err error
				if tc.directory {
					err = os.Mkdir(path, 0700)
				} else {
					err = os.WriteFile(path, []byte("repos: []\n"), 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if got := detectPrekConfig(dir); got != tc.want {
				t.Errorf("detectPrekConfig() = %q; want %q", got, tc.want)
			}
		})
	}
}
