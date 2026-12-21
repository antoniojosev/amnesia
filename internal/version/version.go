// Package version expone la versión del binario, inyectable con -ldflags.
package version

// Version se sobreescribe en build con -X.
var Version = "dev"
