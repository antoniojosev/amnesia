//go:build windows

package workspace

// envMinimoSO son las variables que Windows necesita en una terminal para que
// funcionen las shells, git, node y los instaladores: el perfil de la persona, el
// sistema, las extensiones ejecutables, los temporales y las carpetas de programas.
// Los nombres no distinguen mayúsculas.
func envMinimoSO() []string {
	return []string{
		"USERPROFILE", "USERNAME", "USERDOMAIN", "HOMEDRIVE", "HOMEPATH", "COMPUTERNAME",
		"SystemRoot", "SystemDrive", "windir", "COMSPEC", "PATHEXT", "OS",
		"TEMP", "TMP", "LOCALAPPDATA", "APPDATA", "ALLUSERSPROFILE", "PUBLIC",
		"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "ProgramData",
		"CommonProgramFiles", "CommonProgramFiles(x86)", "CommonProgramW6432",
		"PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS", "PSModulePath",
	}
}
