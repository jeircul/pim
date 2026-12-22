package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	oldContent = "old binary"
	newContent = "new binary"
	latestPath = releasesPath + "/latest"
)

func tarGz(t *testing.T, name, content string) []byte {
	t.Helper()
	return tarGzEntry(t, &tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}, content)
}

func tarGzEntry(t *testing.T, header *tar.Header, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	err := tw.WriteHeader(header)
	_, writeErr := tw.Write([]byte(content))
	if err := errors.Join(err, writeErr, tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipped(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.Write([]byte(content))
	if err := errors.Join(err, zw.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeExe(t *testing.T, name string) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(exe, []byte(oldContent), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Errorf("%s holds %q, %v; want %q", filepath.Base(path), got, err, want)
	}
}

func assertDir(t *testing.T, exe string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(exe))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, want) {
		t.Errorf("install directory holds %v, want %v", names, want)
	}
}

// fakeGitHub serves files by path, answers 404 for any other path, and records
// each request.
type fakeGitHub struct {
	mu       sync.Mutex
	files    map[string][]byte
	requests []string
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.requests = append(g.requests, r.URL.Path)
	body, ok := g.files[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(body)
}

func (g *fakeGitHub) publish(tag, asset string, archive []byte) {
	g.files[latestPath] = fmt.Appendf(nil, `{"tag_name":%q}`, tag)
	g.files["/dl/"+tag+"/"+checksumsFile] = fmt.Appendf(nil, "%x  other.zip\n%x  %s\n", sha256.Sum256(nil), sha256.Sum256(archive), asset)
	g.files["/dl/"+tag+"/"+asset] = archive
}

func (g *fakeGitHub) downloads() int {
	n := 0
	for _, path := range g.requests {
		if strings.HasPrefix(path, "/dl/") {
			n++
		}
	}
	return n
}

// newFixture returns an updater for a binary in a temporary directory, with no
// cosign, against a fake GitHub that has v1.2.3 as its latest release.
func newFixture(t *testing.T, goos string) (*fakeGitHub, updater) {
	t.Helper()
	gh := &fakeGitHub{files: map[string][]byte{}}
	exe := "pim"
	if goos == "windows" {
		exe = "pim.exe"
		gh.publish("v1.2.3", "pim_windows_amd64.zip", zipped(t, "pim.exe", newContent))
	} else {
		gh.publish("v1.2.3", "pim_linux_amd64.tar.gz", tarGz(t, "pim", newContent))
	}
	server := httptest.NewServer(gh)
	t.Cleanup(server.Close)
	return gh, updater{
		client:       server.Client(),
		apiBase:      server.URL,
		downloadBase: server.URL + "/dl",
		exe:          writeExe(t, exe),
		goos:         goos,
		goarch:       "amd64",
		lookPath:     func(string) (string, error) { return "", errors.New("not found") },
		runCosign: func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("cosign must not run")
		},
	}
}

func TestRunWithoutDownload(t *testing.T) {
	tests := []struct {
		name    string
		opts    Options
		want    string
		wantErr string
	}{
		{"up to date", Options{Current: "1.2.3"}, "pim 1.2.3 is up to date", ""},
		{"up to date check", Options{Current: "1.2.3", Check: true}, "pim 1.2.3 is up to date", ""},
		{"check", Options{Current: "1.2.2", Check: true}, "1.2.2 -> v1.2.3 available; run pim update\n", ""},
		{"dev build is newer than its base", Options{Current: "1.2.3-dev.1-gabc1234"}, "newer than the latest stable release v1.2.3; add --pre", ""},
		{"source build", Options{Current: "dev"}, "newest release: v1.2.3", "not a release build"},
		{"source build check", Options{Current: "dev", Check: true}, "newest release: v1.2.3", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gh, u := newFixture(t, "linux")
			var out, errOut strings.Builder
			err := u.run(t.Context(), &out, &errOut, tc.opts)
			if tc.wantErr == "" && err != nil {
				t.Errorf("error = %v, want none", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("error = %v, want %q", err, tc.wantErr)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Errorf("output = %q, want %q", out.String(), tc.want)
			}
			if gh.downloads() != 0 {
				t.Errorf("requests = %v, want no download", gh.requests)
			}
			assertFile(t, u.exe, oldContent)
		})
	}
}

func TestRunReplacesTheBinary(t *testing.T) {
	_, u := newFixture(t, "linux")
	if err := os.Chmod(u.exe, 0o750); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(u.exe)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	if err := u.run(t.Context(), &out, &errOut, Options{Current: "1.2.2"}); err != nil {
		t.Fatal(err)
	}
	assertFile(t, u.exe, newContent)
	assertDir(t, u.exe, "pim")
	info, err := os.Stat(u.exe)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != before.Mode().Perm() {
		t.Errorf("mode = %v, want the old mode %v", info.Mode().Perm(), before.Mode().Perm())
	}
	if want := "Updated pim 1.2.2 -> v1.2.3 (" + u.exe + ")\n"; out.String() != want {
		t.Errorf("output = %q, want %q", out.String(), want)
	}
	if !strings.Contains(errOut.String(), "signature not checked: cosign is not on PATH; the checksum matched") {
		t.Errorf("stderr = %q, want the signature note", errOut.String())
	}
}

func TestRunOnWindowsKeepsTheOldBinaryUntilTheNextRun(t *testing.T) {
	_, u := newFixture(t, "windows")
	if err := os.WriteFile(oldPath(u.exe), []byte("stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	if err := u.run(t.Context(), &out, &errOut, Options{Current: "1.2.2"}); err != nil {
		t.Fatal(err)
	}
	assertFile(t, u.exe, newContent)
	assertFile(t, oldPath(u.exe), oldContent)

	if err := u.run(t.Context(), &out, &errOut, Options{Current: "1.2.3", Check: true}); err != nil {
		t.Fatal(err)
	}
	assertDir(t, u.exe, "pim.exe", "pim.exe.old")
	if err := u.run(t.Context(), &out, &errOut, Options{Current: "1.2.3"}); err != nil {
		t.Fatal(err)
	}
	assertDir(t, u.exe, "pim.exe")
}

func TestRunRefusesAnUnverifiedArchive(t *testing.T) {
	const asset = "/dl/v1.2.3/pim_linux_amd64.tar.gz"
	tests := []struct {
		name    string
		tamper  func(gh *fakeGitHub)
		wantErr string
	}{
		{"checksum mismatch", func(gh *fakeGitHub) { gh.files[asset] = tarGz(t, "pim", "evil") }, "checksum mismatch"},
		{"no checksum line", func(gh *fakeGitHub) {
			gh.files["/dl/v1.2.3/"+checksumsFile] = []byte("00  pim_linux_amd64.tar.gz.sbom.json\n")
		}, "no checksum for pim_linux_amd64.tar.gz"},
		{"no checksum file", func(gh *fakeGitHub) { delete(gh.files, "/dl/v1.2.3/"+checksumsFile) }, "HTTP 404"},
		{"no archive", func(gh *fakeGitHub) { delete(gh.files, asset) }, "HTTP 404"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gh, u := newFixture(t, "linux")
			tc.tamper(gh)
			var out, errOut strings.Builder
			err := u.run(t.Context(), &out, &errOut, Options{Current: "1.2.2"})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want %q", err, tc.wantErr)
			}
			assertFile(t, u.exe, oldContent)
			assertDir(t, u.exe, "pim")
		})
	}
}

func TestLatestPicksTheNewestRelease(t *testing.T) {
	const list = `[
		{"tag_name":"v9.9.9","draft":true},
		{"tag_name":"v1.2.3"},
		{"tag_name":"v1.2.3-dev.9-gabc1234","prerelease":true},
		{"tag_name":"v1.2.3-dev.10-gabc1234","prerelease":true},
		{"tag_name":"v9.9.9/../../evil"},
		{"tag_name":"junk"}]`
	tests := []struct {
		name string
		opts Options
		body string
		want string
	}{
		{"pre", Options{Pre: true}, list, "v1.2.3-dev.10-gabc1234"},
		{"stable", Options{}, `{"tag_name":"v1.2.3"}`, "v1.2.3"},
		{"dev tag marked latest", Options{}, `{"tag_name":"v1.2.3-dev.1-gabc1234"}`, ""},
		{"invalid tag", Options{}, `{"tag_name":"v1.2.3/../../evil"}`, ""},
		{"empty list", Options{Pre: true}, `[]`, ""},
		{"not JSON", Options{}, `<html>`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gh, u := newFixture(t, "linux")
			gh.files[latestPath], gh.files[releasesPath] = []byte(tc.body), []byte(tc.body)
			got, _, err := u.latest(t.Context(), tc.opts)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Errorf("latest = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestRunWithCosign(t *testing.T) {
	fail := errors.New("exit status 1")
	tests := []struct {
		name       string
		versionOut string
		wantMajor  int
		versionErr error
		verifyErr  error
		noBundle   bool
		wantErr    string
		wantNote   string
	}{
		{name: "verified", versionOut: "cosign: A tool\n\nGitVersion:    v2.6.1\nGitCommit:     abc\n", wantMajor: 2},
		{name: "verified by cosign 3", versionOut: "GitVersion:    v3.1.7\n", wantMajor: 3},
		{name: "bad signature", verifyErr: fail, wantErr: "no matching identity"},
		{name: "no bundle", noBundle: true, wantErr: "release v1.2.3 has no signature bundle"},
		{name: "cosign does not start", versionErr: fail, versionOut: "\nshim ERROR no version set\nmore\n", wantNote: "signature not checked: /bin/cosign does not run (exit status 1: shim ERROR no version set); the checksum matched\n"},
		{name: "cosign does not start, silent", versionErr: fail, wantNote: "/bin/cosign does not run (exit status 1); the checksum matched\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gh, u := newFixture(t, "linux")
			if !tc.noBundle {
				gh.files["/dl/v1.2.3/"+bundleFile] = []byte("bundle")
			}
			verified := false
			u.lookPath = func(string) (string, error) { return "/bin/cosign", nil }
			u.runCosign = func(_ context.Context, path string, args ...string) ([]byte, error) {
				if args[0] == "version" {
					return []byte(tc.versionOut), tc.versionErr
				}
				verified = true
				checksums := args[len(args)-1]
				assertFile(t, checksums, string(gh.files["/dl/v1.2.3/"+checksumsFile]))
				bundle := filepath.Join(filepath.Dir(checksums), bundleFile)
				assertFile(t, bundle, "bundle")
				if want := cosignArgs(tc.wantMajor, "v1.2.3", bundle, checksums); path != "/bin/cosign" || !slices.Equal(args, want) {
					t.Errorf("cosign call = %s %v, want %v", path, args, want)
				}
				return []byte("no matching identity"), tc.verifyErr
			}

			var out, errOut strings.Builder
			err := u.run(t.Context(), &out, &errOut, Options{Current: "1.2.2"})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %v, want %q", err, tc.wantErr)
				}
				assertFile(t, u.exe, oldContent)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if verified != (tc.versionErr == nil) {
				t.Errorf("signature verified = %v", verified)
			}
			if note := errOut.String(); !strings.Contains(note, tc.wantNote) || (tc.wantNote == "" && note != "") {
				t.Errorf("stderr = %q, want %q", note, tc.wantNote)
			}
			assertFile(t, u.exe, newContent)
		})
	}
}

func TestCosignArgsPinTheReleaseTag(t *testing.T) {
	want := []string{
		"verify-blob", "--bundle", "b.json",
		"--certificate-identity", "https://github.com/jeircul/pim/.github/workflows/release.yml@refs/tags/v1.2.3",
		"--certificate-oidc-issuer", "https://token.actions.githubusercontent.com", "sums.txt",
	}
	if got := cosignArgs(3, "v1.2.3", "b.json", "sums.txt"); !slices.Equal(got, want) {
		t.Errorf("cosignArgs = %v, want %v", got, want)
	}
}

func TestNewBundleFormatOnlyBeforeCosign3(t *testing.T) {
	for _, tc := range []struct {
		output string
		want   bool
	}{
		{"cosign: A tool\nGitVersion:    v2.4.1\nGitCommit:     abc\n", true},
		{"GitVersion:    v2.6.1\r\n", true},
		{"GitVersion:    v3.0.1\n", false},
		{"GitVersion:    v10.0.0\n", false},
		{"GitVersion:    devel\n", false},
		{"", false},
	} {
		args := cosignArgs(cosignMajor([]byte(tc.output)), "v1.2.3", "b.json", "sums.txt")
		if got := slices.Contains(args, "--new-bundle-format"); got != tc.want {
			t.Errorf("cosign version %q: --new-bundle-format passed = %v, want %v", tc.output, got, tc.want)
		}
	}
}

func TestRunThroughASymlinkKeepsTheLink(t *testing.T) {
	_, u := newFixture(t, "linux")
	target, link := u.exe, filepath.Join(t.TempDir(), "pim")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	var err error
	if u.exe, err = resolveExe(link); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	if err := u.run(t.Context(), &out, &errOut, Options{Current: "1.2.2"}); err != nil {
		t.Fatal(err)
	}
	assertFile(t, target, newContent)
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("link points to %q, %v; want %q", got, err, target)
	}
}

func TestRateLimitIsExplained(t *testing.T) {
	for _, tc := range []struct {
		code      int
		remaining string
		want      bool
	}{
		{http.StatusForbidden, "0", true},
		{http.StatusTooManyRequests, "0", true},
		{http.StatusForbidden, "12", false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", tc.remaining)
			w.Header().Set("X-RateLimit-Reset", "1700000000")
			w.WriteHeader(tc.code)
		}))
		u := updater{client: server.Client(), apiBase: server.URL}
		var out, errOut strings.Builder
		err := u.run(t.Context(), &out, &errOut, Options{Current: "1.2.2"})
		server.Close()
		if err == nil || strings.Contains(err.Error(), "rate limit reached; retry after ") != tc.want {
			t.Errorf("HTTP %d with %s requests left: error = %v, want rate limit %v", tc.code, tc.remaining, err, tc.want)
		}
	}
}
