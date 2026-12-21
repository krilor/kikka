package main

import "testing"

func TestResumeCommand(t *testing.T) {
	for _, tt := range []struct{ executable, launcher, want string }{
		{"./kikka", "", "./kikka --resume ID"},
		{"/tmp/go-build/exe/kikka", "just", "just run --resume ID"},
		{"./it's kikka", "", `'./it'"'"'s kikka' --resume ID`},
	} {
		if got := resumeCommand(tt.executable, tt.launcher, "ID"); got != tt.want {
			t.Errorf("resumeCommand(%q, %q) = %q; want %q", tt.executable, tt.launcher, got, tt.want)
		}
	}
}
