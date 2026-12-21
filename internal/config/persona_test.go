package config

import "testing"

func TestLimpiarPersona(t *testing.T) {
	for entrada, quiero := range map[string]string{
		`DESKTOP-AB12\Olgar`: "olgar",
		"ana-dev":            "ana-dev",
		"ana@empresa.com":    "ana",
		"José Pérez":         "jos-p-rez",
		"   ":                "",
		"a:b":                "a-b",
	} {
		if got := LimpiarPersona(entrada); got != quiero {
			t.Errorf("LimpiarPersona(%q) = %q, quiero %q", entrada, got, quiero)
		}
	}
}
