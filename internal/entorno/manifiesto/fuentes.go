package manifiesto

// LeerCompose lee y combina los archivos compose dados (rutas relativas a dir,
// en el orden en que se combinan), sin salir de dir ni por «..» ni por enlaces
// simbólicos. Un archivo que no existe o no se puede interpretar es un error.
// Es lo que necesita quien arranca el entorno para saber qué servicios tiene el
// manifiesto efectivo (que puede ser el propio, no el que detectó el borrador).
func LeerCompose(dir string, archivos []string) (*Compose, error) {
	return nuevoRepo(dir).leerCompose(archivos, nil)
}

// LeerComposeEnv es LeerCompose resolviendo las variables de los puertos como
// lo haría Compose: con env y, si la variable no está ahí, con el .env de la
// carpeta del primer archivo (el directorio de proyecto de Compose, que no es
// la raíz del repo si el compose está en una subcarpeta). Los valores solo se
// usan para decidir los puertos; no salen en el resultado.
func LeerComposeEnv(dir string, archivos []string, env map[string]string) (*Compose, error) {
	if env == nil {
		env = map[string]string{}
	}
	return nuevoRepo(dir).leerCompose(archivos, env)
}

// LeerDevcontainer lee el devcontainer.json en ruta (relativa a dir). Los
// avisos dicen qué se ignoró y por qué.
func LeerDevcontainer(dir, ruta string) (*Devcontainer, []string, error) {
	b, err := nuevoRepo(dir).leer(ruta)
	if err != nil {
		return nil, nil, err
	}
	return parsearDevcontainer(ruta, b)
}
