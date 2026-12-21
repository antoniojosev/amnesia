package sensor

import (
	"strings"
	"testing"
)

func TestTacharValoresConocidosDelEntorno(t *testing.T) {
	RegistrarSecretos(map[string]string{
		"GRAFANA_TOKEN_QA":         "glsa_abcDEF123456789",
		"AWS_SECRET_ACCESS_KEY":    "wJalrXUtnFEMIK7MDENGbPxRfiCY",
		"SSH_AUTH_SOCK":            "/run/user/1000/ssh-agent.sock",
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus",
		"GRAFANA_URL_QA":           "https://grafana.qa.example.net",
		"CORTO_TOKEN":              "abc",
	})
	t.Cleanup(func() { RegistrarSecretos(nil) })
	s := Tachar("el agente anotó glsa_abcDEF123456789 y wJalrXUtnFEMIK7MDENGbPxRfiCY en la nota; socket /run/user/1000/ssh-agent.sock; url https://grafana.qa.example.net; abc")
	for _, secreto := range []string{"glsa_abcDEF123456789", "wJalrXUtnFEMIK7MDENGbPxRfiCY"} {
		if strings.Contains(s, secreto) {
			t.Errorf("quedó %q en %q", secreto, s)
		}
	}
	for _, normal := range []string{"/run/user/1000/ssh-agent.sock", "https://grafana.qa.example.net", "; abc"} {
		if !strings.Contains(s, normal) {
			t.Errorf("no debía tachar %q: %q", normal, s)
		}
	}
}
