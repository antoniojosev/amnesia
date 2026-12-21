.PHONY: build web test vet dist dist-windows
VERSION := $(shell git describe --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -ldflags "-X github.com/antoniojosev/amnesia/internal/version.Version=$(VERSION)"
build: web
	go build $(LDFLAGS) -o bin/amnesia ./cmd/amnesia
web:
	cd web && npm ci --no-audit --no-fund && npm run build
test:
	go test ./...
vet:
	go vet ./...
# Lo que se instala en Windows: un solo amnesia.exe que lleva dentro, comprimido, el
# binario de Linux de su arquitectura (el orquestador de Windows lo copia a una distro
# WSL al instalarla o actualizarla). Se compila primero el de
# Linux, se incrusta y se borra para que los demás builds no lo lleven. Para distros
# arm64 en un Windows amd64 queda el archivo suelto bin/amnesia-linux-arm64.
INCRUSTADO := internal/distros/incrustado/datos
dist-windows: web
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o bin/amnesia-linux-amd64 ./cmd/amnesia
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(LDFLAGS) -o bin/amnesia-linux-arm64 ./cmd/amnesia
	gzip -9 -c bin/amnesia-linux-amd64 > $(INCRUSTADO)/amnesia-linux-amd64.gz
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(LDFLAGS) -o bin/amnesia.exe ./cmd/amnesia; \
	  estado=$$?; rm -f $(INCRUSTADO)/*.gz; exit $$estado

# Lo que se sube a una release de GitHub (en dist/): el binario de Linux por arquitectura en un .tar.gz
# con LICENSE y README, el amnesia.exe de Windows (con el de Linux incrustado) y SHA256SUMS. Los
# nombres no llevan versión para que .../releases/latest/download/<archivo> sirva siempre.
dist: dist-windows
	rm -rf dist && mkdir -p dist
	for arch in amd64 arm64; do \
	  d=dist/amnesia-linux-$$arch && mkdir -p $$d && \
	  cp bin/amnesia-linux-$$arch $$d/amnesia && cp LICENSE README.md README.es.md $$d/ && \
	  tar -C dist -czf dist/amnesia-linux-$$arch.tar.gz amnesia-linux-$$arch && rm -rf $$d; \
	done
	cp bin/amnesia.exe dist/amnesia-windows-amd64.exe
	cd dist && sha256sum * > SHA256SUMS
