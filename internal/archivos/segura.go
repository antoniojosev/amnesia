package archivos

// RutaSegura valida rel (relativa, sin `..`, sin `.git`, sin escapar por
// symlinks) y devuelve la ruta absoluta real y su forma limpia. Es la misma
// validación de las demás operaciones, para quien necesita leer fuera de aquí
// (p. ej. la superficie Git).
func (r Raiz) RutaSegura(rel string) (abs, limpia string, err error) {
	return r.resolver(rel)
}
