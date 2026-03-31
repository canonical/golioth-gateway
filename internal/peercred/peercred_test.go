package peercred

import "testing"

func TestParseSnapFromCgroup(t *testing.T) {
	tests := []struct {
		name string
		line string
		want string
	}{
		{
			name: "systemd service",
			line: "0::/system.slice/snap.mysnap.myservice.service",
			want: "mysnap",
		},
		{
			name: "user scope",
			line: "0::/user.slice/user-1000.slice/user@1000.service/snap.hello-world.hello.1234abcd.scope",
			want: "hello-world",
		},
		{
			name: "no snap",
			line: "0::/user.slice/user-1000.slice/session-1.scope",
			want: "",
		},
		{
			name: "empty line",
			line: "",
			want: "",
		},
		{
			name: "snap prefix only",
			line: "0::/snap.incomplete",
			want: "",
		},
		{
			name: "nested path after snap segment",
			line: "0::/system.slice/snap.telemagent.daemon.service/extra",
			want: "telemagent",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseSnapFromCgroup(tt.line)
			if got != tt.want {
				t.Errorf("parseSnapFromCgroup(%q) = %q, want %q", tt.line, got, tt.want)
			}
		})
	}
}
