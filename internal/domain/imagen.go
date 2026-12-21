package domain

import "regexp"

// imagenRe acepta «nombre[:tag][@sha256:…]» y «[registro[:puerto]/]ruta[:tag][@sha256:…]».
var imagenRe = regexp.MustCompile(`^(?:` +
	`[A-Za-z0-9][A-Za-z0-9._-]*(?::[0-9]{1,5})?(?:/[a-z0-9][a-z0-9._-]*)+` +
	`|[a-z0-9][a-z0-9._-]*` +
	`)(?::[A-Za-z0-9._-]{1,128})?(?:@sha256:[0-9a-f]{64})?$`)

// ImagenValida dice si s tiene la forma de una referencia de imagen de
// contenedor que amnesia acepta (por ejemplo, la del atrapa-correos): sin
// espacios, opciones ni nada que una línea de comandos pueda leer como otra cosa.
func ImagenValida(s string) bool { return len(s) <= 255 && imagenRe.MatchString(s) }
