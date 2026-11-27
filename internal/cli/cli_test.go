//go:build windows

package cli

import "testing"

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want Action
	}{
		{
			name: "no args starts daemon",
			args: nil,
			want: Action{Mode: ModeDaemon, Minimized: false},
		},
		{
			name: "minimized starts minimized daemon",
			args: []string{"--minimized"},
			want: Action{Mode: ModeDaemon, Minimized: true},
		},
		{
			name: "uninstall enters uninstall mode",
			args: []string{"--uninstall"},
			want: Action{Mode: ModeUninstall},
		},
		{
			name: "COM embedding flag starts daemon",
			args: []string{"-Embedding"},
			want: Action{Mode: ModeDaemon, Minimized: false},
		},
		{
			name: "file path triggers file mode",
			args: []string{`C:\Users\test\archivo.docx`},
			want: Action{Mode: ModeFile, FilePath: `C:\Users\test\archivo.docx`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseArgs(tc.args)
			if got != tc.want {
				t.Fatalf("ParseArgs(%v) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}
