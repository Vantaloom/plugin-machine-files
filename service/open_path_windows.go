package service

import (
	"os"
	"path/filepath"
)

// systemOpener: Explorer opens a file with its associated program (the shell starts that program with a normal window,
// unlike rundll32's FileProtocolHandler, which would pass on our hidden window state).
func systemOpener(path string) (string, []string, error) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "explorer.exe"), []string{path}, nil
}
