package proxy

import (
	"os"

	"golang.org/x/sys/windows"
)

func checkProtectedTUNInstall(corePath string) error {
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return tunPreflightError{errTUNProgramFiles, err}
	}
	exe, err := os.Executable()
	if err != nil {
		return tunPreflightError{errTUNExecutablePath, err}
	}
	return checkTUNInstallPaths(programFiles, exe, corePath)
}
