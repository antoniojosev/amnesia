package main

import (
	"strings"
	"testing"
)

func TestGenerarUnit(t *testing.T) {
	u := generarUnit("/usr/bin/amnesia", "/x", "/x", nil)
	for _, s := range []string{"Type=simple", "ExecStart=/usr/bin/amnesia serve", "Restart=on-failure", "RestartSec=2", "KillMode=mixed", "WantedBy=default.target"} {
		if !strings.Contains(u, s) {
			t.Errorf("falta %q", s)
		}
	}
	if strings.Contains(u, "AMNESIA_HOME") {
		t.Error("no debe fijar AMNESIA_HOME con el home por defecto")
	}
	if !strings.Contains(generarUnit("/b", "/otro", "/x", nil), "Environment=AMNESIA_HOME=/otro") {
		t.Error("falta AMNESIA_HOME")
	}
}

func TestUnitCopiaDistroYPathLinux(t *testing.T) {
	u := generarUnit("/b", "/x", "/x", map[string]string{
		"WSL_DISTRO_NAME": "Ubuntu-Trabajo",
		"PATH":            "/home/ana/.local/bin:/usr/bin:/mnt/c/Program Files/Git/cmd:/mnt/c/WINDOWS",
	})
	for _, s := range []string{`Environment="WSL_DISTRO_NAME=Ubuntu-Trabajo"`, `Environment="PATH=/home/ana/.local/bin:/usr/bin"`} {
		if !strings.Contains(u, s) {
			t.Errorf("falta %s en:\n%s", s, u)
		}
	}
}

func TestPathLinuxFnmEstable(t *testing.T) {
	antes := fnmDefault
	defer func() { fnmDefault = antes }()
	fnmDefault = func() string { return "/h/.local/share/fnm/aliases/default/bin" }
	got := pathLinux("/run/user/1000/fnm_multishells/123_456/bin:/usr/bin")
	if got != "/h/.local/share/fnm/aliases/default/bin:/usr/bin" {
		t.Fatalf("pathLinux = %q", got)
	}
	fnmDefault = func() string { return "" }
	if got := pathLinux("/run/user/1000/fnm_multishells/1/bin:/usr/bin"); got != "/usr/bin" {
		t.Fatalf("sin fnm default = %q", got)
	}
}
