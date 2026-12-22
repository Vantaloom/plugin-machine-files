package service

func systemOpener(path string) (string, []string, error) {
	return "/usr/bin/open", []string{path}, nil
}
