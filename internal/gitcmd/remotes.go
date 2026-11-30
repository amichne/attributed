package gitcmd

import (
	"errors"
	"strings"
)

// RemoteURLs returns the fetch URL of every configured remote.
func (repo *Repo) RemoteURLs() ([]string, error) {
	out, err := repo.run("read remote URLs", nil, "config", "--get-regexp", `^remote\..*\.url$`)
	if err != nil {
		var commandErr *CommandError
		if errors.As(err, &commandErr) && commandErr.ExitCode == 1 {
			return nil, nil
		}
		return nil, err
	}
	var urls []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if _, url, found := strings.Cut(line, " "); found && url != "" {
			urls = append(urls, url)
		}
	}
	return urls, nil
}
