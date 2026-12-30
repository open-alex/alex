package node

import (
	"maps"
	"testing"
)

func TestWhatADeviceFindsOutAboutItself(t *testing.T) {
	type files = map[string]int
	for name, tc := range map[string]struct {
		m        machine
		env      map[string]string
		files    files
		commands map[string]bool
		want     map[string]string
	}{
		"Mac in use":              {m: machine{os: "darwin", arch: "arm64"}, files: files{"/dev/console": 501, "/Applications/Google Chrome.app": 0}, want: map[string]string{"display": "gui", "browser": "yes", "gpu": "apple"}},
		"Mac nobody is logged in": {m: machine{os: "darwin", arch: "amd64"}, files: files{"/dev/console": 0}, want: map[string]string{"display": "headless"}},
		"browser at home":         {m: machine{os: "darwin", arch: "amd64"}, files: files{"/dev/console": 502, "/home/me/Applications/Firefox.app": 501}, want: map[string]string{"display": "headless", "browser": "yes"}},
		"server with a GPU":       {m: machine{os: "linux"}, files: files{"/dev/nvidiactl": 0, "/tmp/.X11-unix/X0": 42}, want: map[string]string{"display": "headless", "gpu": "nvidia"}},
		"over ssh -X":             {m: machine{os: "linux"}, env: map[string]string{"DISPLAY": "localhost:10.0"}, files: files{"/dev/kfd": 0}, want: map[string]string{"display": "headless", "gpu": "amd"}},
		"desktop":                 {m: machine{os: "linux"}, env: map[string]string{"DISPLAY": ":0"}, commands: map[string]bool{"firefox": true}, want: map[string]string{"display": "gui", "browser": "yes"}},
		"service on a desktop":    {m: machine{os: "linux"}, env: map[string]string{"XDG_RUNTIME_DIR": "/run/user/501"}, files: files{"/run/user/501/wayland-0": 501}, want: map[string]string{"display": "gui"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := tc.m
			m.home, m.uid = "/home/me", 501
			m.env = func(k string) string { return tc.env[k] }
			m.command = func(k string) bool { return tc.commands[k] }
			m.owner = func(k string) int {
				if uid, ok := tc.files[k]; ok {
					return uid
				}
				return -1
			}
			if got := m.labels(); !maps.Equal(got, tc.want) {
				t.Fatalf("%v, want %v", got, tc.want)
			}
		})
	}
	d := &Daemon{cfg: DaemonConfig{Labels: map[string]string{"display": "wall"}}}
	if got, ok := d.detected()["display"]; ok {
		t.Fatalf("%s was looked up although he named it", got)
	}
}
