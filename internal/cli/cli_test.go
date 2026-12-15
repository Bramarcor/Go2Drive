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
			name: "version enters version mode",
			args: []string{"--version"},
			want: Action{Mode: ModeVersion},
		},
		{
			name: "self-test enters self-test mode",
			args: []string{"--self-test"},
			want: Action{Mode: ModeSelfTest},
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

func TestHandleEarlyExitVersionAndSelfTest(t *testing.T) {
	t.Run("version", func(t *testing.T) {
		handled, minimized, err := HandleEarlyExit([]string{"--version"})
		if !handled || minimized || err != nil {
			t.Fatalf("HandleEarlyExit(--version) = (%v, %v, %v), want (true, false, nil)", handled, minimized, err)
		}
	})
	t.Run("self-test", func(t *testing.T) {
		handled, minimized, err := HandleEarlyExit([]string{"--self-test"})
		if !handled || minimized || err != nil {
			t.Fatalf("HandleEarlyExit(--self-test) = (%v, %v, %v), want (true, false, nil)", handled, minimized, err)
		}
	})
}
