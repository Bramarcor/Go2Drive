package update

import "testing"

func TestIsNewerVersion(t *testing.T) {
	tests := []struct {
		name      string
		candidate string
		current   string
		want      bool
		wantErr   bool
	}{
		{name: "patch newer", candidate: "0.1.1", current: "0.1.0", want: true},
		{name: "minor newer", candidate: "0.2.0", current: "0.1.9", want: true},
		{name: "major newer", candidate: "1.0.0", current: "0.9.9", want: true},
		{name: "same version", candidate: "0.2.0", current: "0.2.0", want: false},
		{name: "older version", candidate: "0.1.0", current: "0.2.0", want: false},
		{name: "v prefix accepted", candidate: "v0.2.0", current: "0.1.0", want: true},
		{name: "build metadata ignored", candidate: "0.2.0+build.1", current: "0.2.0", want: false},
		{name: "release newer than prerelease", candidate: "0.2.0", current: "0.2.0-rc.1", want: true},
		{name: "prerelease older than release", candidate: "0.2.0-rc.1", current: "0.2.0", want: false},
		{name: "prerelease order alpha before beta", candidate: "0.2.0-beta", current: "0.2.0-alpha", want: true},
		{name: "prerelease numeric order", candidate: "0.2.0-rc.2", current: "0.2.0-rc.10", want: false},
		{name: "numeric before alphanumeric", candidate: "0.2.0-1", current: "0.2.0-alpha", want: false},
		{name: "invalid candidate", candidate: "nope", current: "0.1.0", wantErr: true},
		{name: "invalid current", candidate: "0.2.0", current: "bad", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := isNewerVersion(tc.candidate, tc.current)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("isNewerVersion(%q, %q) error: %v", tc.candidate, tc.current, err)
			}
			if got != tc.want {
				t.Fatalf("isNewerVersion(%q, %q) = %v, want %v", tc.candidate, tc.current, got, tc.want)
			}
		})
	}
}

func TestParseSemverRejectsMalformed(t *testing.T) {
	for _, v := range []string{"", "1", "1.2", "1.2.3.4", "01.2.3", "1.2.3-", "1.2.3-01", "1.2.3-rc..1"} {
		if _, err := parseSemver(v); err == nil {
			t.Errorf("parseSemver(%q) succeeded, want error", v)
		}
	}
}
