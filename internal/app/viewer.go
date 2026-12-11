package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/amichne/attributed/internal/ledgercmd"
	"github.com/amichne/attributed/internal/version"
)

const viewerName = "git-attributed-ledger"

func runLedger(env *Env, c *command, args []string) (int, error) {
	if _, err := ledgercmd.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(env.Stdout, c.usage)
			return ExitSuccess, nil
		}
		return commandUsageError(env, c, err)
	}
	if _, err := discoverForEnv(env); err != nil {
		return operationalError(env, c.name, err)
	}
	path, err := viewerPath(env.Stderr)
	if err != nil {
		return operationalError(env, c.name, err)
	}
	cmd := exec.Command(path, args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = env.Dir, env.Stdin, env.Stdout, env.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			return exit.ExitCode(), err // The viewer already wrote its diagnostic.
		}
		return operationalError(env, c.name, err)
	}
	return ExitSuccess, nil
}

func viewerPath(stderr io.Writer) (string, error) {
	if path := os.Getenv("GIT_ATTRIBUTED_LEDGER"); path != "" {
		if !filepath.IsAbs(path) {
			return "", errors.New("GIT_ATTRIBUTED_LEDGER must be an absolute executable path")
		}
		return path, nil
	}
	tag := version.Version
	if tag == "dev" {
		// go install ...@vX.Y.Z records the version without our release ldflags.
		if build, ok := debug.ReadBuildInfo(); ok {
			tag = build.Main.Version
		}
	}
	if !regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(tag) ||
		(runtime.GOOS != "darwin" && runtime.GOOS != "linux") ||
		(runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return "", errors.New("no matching release viewer for this build, set GIT_ATTRIBUTED_LEDGER to the absolute path of git-attributed-ledger")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	platform := runtime.GOOS + "_" + runtime.GOARCH
	path := filepath.Join(cache, "git-attributed", "ledger", tag, platform, viewerName)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			return "", fmt.Errorf("invalid cached viewer at %s", path)
		}
		return path, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	fmt.Fprintf(stderr, "Installing %s %s from GitHub...\n", viewerName, tag)
	archive := viewerName + "_" + tag + "_" + platform + ".tar.gz"
	root := "https://github.com/amichne/attributed/releases/download/" + tag + "/"
	checksums, err := downloadAsset(root+"checksums.txt", 1<<20)
	if err != nil {
		return "", err
	}
	data, err := downloadAsset(root+archive, 32<<20)
	if err != nil {
		return "", err
	}
	if err := installViewer(path, archive, checksums, data); err != nil {
		return "", err
	}
	return path, nil
}

// Use curl only on a cache miss, keeping the HTTP stack out of the hook
// binary. Disable user config and allow only HTTPS, including redirects.
func downloadAsset(url string, limit int) ([]byte, error) {
	cmd := exec.Command("curl", "--disable", "--proto", "=https", "--fail", "--silent",
		"--show-error", "--location", "--max-time", "60", "--max-filesize", fmt.Sprint(limit), url)
	data, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("download %s: %w: %s", url, err, strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("download %s exceeds %d bytes", url, limit)
	}
	return data, nil
}

// Verify the release archive before unpacking. Copy only the named regular
// file into a private temporary file so no partial executable is observable.
func installViewer(path, archive string, checksums, data []byte) error {
	expected := fmt.Sprintf("%x  %s", sha256.Sum256(data), archive)
	if !slices.Contains(strings.Split(string(checksums), "\n"), expected) {
		return fmt.Errorf("SHA-256 verification failed for %s", archive)
	}
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer z.Close()
	r := tar.NewReader(z)
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%s missing from %s", viewerName, archive)
		}
		if err != nil {
			return err
		}
		if h.Name != viewerName {
			continue
		}
		if h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > 64<<20 {
			return fmt.Errorf("invalid %s in %s", viewerName, archive)
		}
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		f, err := os.CreateTemp(dir, ".ledger-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, copyErr := io.Copy(f, r)
		if err := errors.Join(copyErr, f.Close()); err != nil {
			return err
		}
		if err := os.Chmod(f.Name(), 0700); err != nil {
			return err
		}
		return os.Rename(f.Name(), path)
	}
}
