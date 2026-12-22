package ajustes

// Las claves son las rutas del yaml (en inglés) y son también
// lo que la API expone a la interfaz.
//
// Host son los ajustes de <home>/config.yaml que se cambian desde la interfaz.
// El daemon los lee al arrancar: todos se aplican al reiniciarlo. Los que
// cambian cómo se llega al daemon (dirección, red, nombres, peers) solo desde
// este equipo. «host» no está: es la identidad de los tableros.
var Host = []Def{
	{Clave: "person", Tipo: Texto, Reinicio: true},
	{Clave: "log.level", Tipo: Texto, Opciones: []string{"debug", "info", "warn", "error"}, Reinicio: true},
	{Clave: "closing.model", Tipo: Texto, Reinicio: true},
	{Clave: "listen", Tipo: Texto, SoloLocal: true, Reinicio: true},
	{Clave: "allow_network", Tipo: Bool, SoloLocal: true, Reinicio: true},
	{Clave: "allowed_hosts", Tipo: Lista, SoloLocal: true, Reinicio: true},
	{Clave: "network_ip", Tipo: Texto, SoloLocal: true, Reinicio: true},
	{Clave: "peers.dir", Tipo: Texto, SoloLocal: true, Reinicio: true},
	{Clave: "peers.orchestrator", Tipo: Bool, SoloLocal: true, Reinicio: true},
	{Clave: "sensor.length_s", Tipo: Entero, Min: 0, Max: 86400, Reinicio: true},
	{Clave: "channel.max_per_hour", Tipo: Entero, Min: 0, Max: 1000, Reinicio: true},
	{Clave: "channel.max_tokens", Tipo: Entero, Min: 0, Max: 100000, Reinicio: true},
	{Clave: "channel.channels", Tipo: Bool, Reinicio: true},
	{Clave: "threads.archive_days", Tipo: Entero, Min: 0, Max: 3650, Reinicio: true},
	{Clave: "prs.refresh_s", Tipo: Entero, Min: -1, Max: 86400, Reinicio: true},
	{Clave: "prs.max_per_cycle", Tipo: Entero, Min: 0, Max: 200, Reinicio: true},
	{Clave: "snapshots.max_per_env", Tipo: Entero, Min: 0, Max: 1000, Reinicio: true},
	{Clave: "snapshots.max_mb", Tipo: Entero, Min: 0, Max: 1 << 20, Reinicio: true},
	{Clave: "permissions.wait_s", Tipo: Entero, Min: -1, Max: 600, Reinicio: true},
	{Clave: "permissions.destructive", Tipo: Lista, Reinicio: true},
	{Clave: "updates.check", Tipo: Bool, Reinicio: true},
	// Se lee al momento: no espera a reiniciar.
	{Clave: "general_access", Tipo: Texto, Opciones: []string{"full", "delegate", "view", "none"}},
}

// Workspace son los ajustes del yaml de un workspace que se cambian desde la
// interfaz. Se aplican al momento: el daemon recarga el workspace tras guardar.
// La carpeta de los worktrees decide dónde se escribe en disco: solo desde este equipo.
var Workspace = []Def{
	{Clave: "worktrees.branch", Tipo: Texto},
	{Clave: "worktrees.default_base", Tipo: Texto},
	{Clave: "worktrees.path", Tipo: Texto, SoloLocal: true},
	{Clave: "prs.qa_branch", Tipo: Texto},
	{Clave: "model", Tipo: Texto},
	{Clave: "cleanup.destroy_days", Tipo: Entero, Min: -1, Max: 3650},
	{Clave: "closing.model", Tipo: Texto},
	{Clave: "closing.blocking", Tipo: Bool},
	{Clave: "ports.from", Tipo: Entero, Min: 1, Max: 65535},
	{Clave: "ports.to", Tipo: Entero, Min: 1, Max: 65535},
	{Clave: "permissions.destructive", Tipo: Lista},
	{Clave: "general_access", Tipo: Texto, Opciones: []string{"full", "delegate", "view", "none"}},
}
