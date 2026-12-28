package domain

import "strings"

// ConPorque une una decisión y su razón en una línea: «Usar sqlite. Por qué: ya
// está». Si la decisión ya termina en un signo de cierre, no le añade otro punto.
func ConPorque(que, porque string) string {
	que, porque = strings.TrimSpace(que), strings.TrimSpace(porque)
	if porque == "" {
		return que
	}
	if que != "" && !strings.ContainsAny(que[len(que)-1:], ".!?") && !strings.HasSuffix(que, "…") {
		que += "."
	}
	return strings.TrimSpace(que + " Por qué: " + porque)
}
