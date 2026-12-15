package main

import "testing"

func TestValidateReleaseNotes(t *testing.T) {
	tests := []struct {
		name    string
		notes   string
		wantErr bool
	}{
		{
			name: "con política de firma",
			notes: "# v0.2.2\n\nNovedades.\n\n" +
				"**Code signing policy:** Free code signing provided by SignPath.io, certificate by SignPath Foundation. " +
				"Alcance, roles y verificación: https://bramarcor.github.io/Go2Drive/code-signing.html.",
		},
		{
			name:    "sin política de firma",
			notes:   "# v0.2.2\n\nNovedades.\n",
			wantErr: true,
		},
		{
			name:    "solo el término Code signing policy",
			notes:   "# v0.2.2\n\nCode signing policy: ver README.\n",
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateReleaseNotes(tc.notes)
			if tc.wantErr && err == nil {
				t.Fatalf("validateReleaseNotes() = nil, want error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateReleaseNotes() error = %v", err)
			}
		})
	}
}
