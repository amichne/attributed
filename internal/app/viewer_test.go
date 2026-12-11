package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/amichne/attributed/internal/version"
)

func TestLedgerOfflineUsage(t *testing.T) {
	t.Setenv("GIT_ATTRIBUTED_LEDGER", "invalid")
	for _, args := range [][]string{{"help", "ledger"}, {"ledger", "--help"}} {
		code, out, stderr, err := appRun(t.TempDir(), time.Time{}, nil, args...)
		if err != nil || code != ExitSuccess || stderr != "" || !strings.Contains(out, "--filter") {
			t.Fatalf("%v: %d %q %q %v", args, code, out, stderr, err)
		}
	}
	for _, args := range [][]string{
		{"--limit", "0"}, {"--filter", "unknown"}, {"--commit", "HEAD", "--search", "abc"},
		{"--commit="}, {"--commit=-p"}, {"--missing"}, {"stray"},
	} {
		code, out, stderr, err := appRun(t.TempDir(), time.Time{}, nil, append([]string{"ledger"}, args...)...)
		if err == nil || code != ExitUsage || out != "" || !strings.Contains(stderr, "Usage:") {
			t.Fatalf("%v: %d %q %q %v", args, code, out, stderr, err)
		}
	}
}

func viewerArchive(t *testing.T, name, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	if err := w.WriteHeader(&tar.Header{Name: name, Size: int64(len(content)), Mode: 0755}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestViewerRefusesBadArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), viewerName)
	for _, data := range [][]byte{[]byte("invalid"), viewerArchive(t, "../"+viewerName, "bad"), viewerArchive(t, viewerName, "")} {
		sums := fmt.Appendf(nil, "%x  archive\n", sha256.Sum256(data))
		if err := installViewer(path, "archive", sums, data); err == nil {
			t.Fatal("accepted invalid archive")
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("installation left an executable: %v", err)
		}
	}
}

func TestLedgerFirstUseAndCache(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("release platforms only")
	}
	root := appRepo(t)
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("GIT_ATTRIBUTED_LEDGER", "")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := version.Version
	t.Cleanup(func() { version.Version = old })
	version.Version = "v1.2.3"
	asset := viewerName + "_v1.2.3_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	data := viewerArchive(t, viewerName, `#!/bin/sh
printf '%s|%s|%s\n' "$PWD" "$1" "$2"
cat
echo diagnostic >&2
exit 7
`)
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(asset, data)
	write("curl", []byte(`#!/bin/sh
for url do :; done
case "$url" in
  https://github.com/amichne/attributed/releases/download/v1.2.3/*) cat "$HOME/${url##*/}" ;;
  *) exit 1 ;;
esac
`))
	write("checksums.txt", fmt.Appendf(nil, "%x  wrong.tar.gz\n", sha256.Sum256(data)))
	run := func() (int, string, string, error) {
		return appRun(root, time.Time{}, strings.NewReader("input"), "ledger", "--author", "Test User")
	}
	if code, out, stderr, err := run(); code != ExitFailure || err == nil || out != "" || !strings.Contains(stderr, "SHA-256") {
		t.Fatalf("mismatched checksum: %d %q %q %v", code, out, stderr, err)
	}
	write("checksums.txt", fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(data), asset))
	for i := 0; i < 2; i++ {
		code, out, stderr, err := run()
		if code != 7 || err == nil || out != root+"|--author|Test User\ninput" ||
			strings.Contains(stderr, "Installing") != (i == 0) || !strings.HasSuffix(stderr, "diagnostic\n") {
			t.Fatalf("launch %d: %d %q %q %v", i, code, out, stderr, err)
		}
		write("curl", []byte("#!/bin/sh\nexit 1\n"))
	}
}
