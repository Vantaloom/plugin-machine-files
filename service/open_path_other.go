//go:build !windows && !darwin

package service

import (
	"errors"

	"vantaloom.dev/sdk/go/proc"
)

func systemOpener(path string) (string, []string, error) {
	bin, ok := proc.ResolveExecutable("xdg-open")
	if !ok {
		return "", nil, errors.New("machine-files: xdg-open is not installed, so there is no default program to open files with")
	}
	return bin, []string{path}, nil
}
