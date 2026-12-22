// Package update replaces the running pim binary with the newest GitHub release.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	releasesPath  = "/repos/jeircul/pim/releases"
	checksumsFile = "pim_checksums.txt"
	bundleFile    = checksumsFile + ".sigstore.json"

	maxReleaseList = 5 << 20
	maxChecksums   = 1 << 20
	maxArchive     = 100 << 20
)

// Options controls one update run.
type Options struct {
	// Current is the version of the running binary.
	Current string
	// Check reports the newest release and changes nothing.
	Check bool
	// Pre also considers pre-releases.
	Pre bool
}

// Run finds the newest release and, unless opts.Check is set, replaces the running
// binary with it. The archive must match its line in the release checksum file.
func Run(ctx context.Context, out, errOut io.Writer, opts Options) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate pim binary: %w", err)
	}
	exe, err = resolveExe(exe)
	if err != nil {
		return err
	}
	u := updater{
		client:       http.DefaultClient,
		apiBase:      "https://api.github.com",
		downloadBase: "https://github.com/jeircul/pim/releases/download",
		exe:          exe,
		goos:         runtime.GOOS,
		goarch:       runtime.GOARCH,
		lookPath:     exec.LookPath,
		runCosign:    runCommand,
	}
	return u.run(ctx, out, errOut, opts)
}

// resolveExe follows symlinks, so an update replaces the binary and not a link to it.
func resolveExe(path string) (string, error) {
	exe, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("locate pim binary: %w", err)
	}
	return exe, nil
}

func runCommand(ctx context.Context, path string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, path, args...).CombinedOutput()
}

type updater struct {
	client       *http.Client
	apiBase      string
	downloadBase string
	exe          string
	goos         string
	goarch       string
	lookPath     func(file string) (string, error)
	runCosign    func(ctx context.Context, path string, args ...string) ([]byte, error)
}

func (u updater) run(ctx context.Context, out, errOut io.Writer, opts Options) error {
	tag, latest, err := u.latest(ctx, opts)
	if err != nil {
		return fmt.Errorf("find newest release: %w", err)
	}

	current, ok := parseVersion(opts.Current)
	if !ok {
		fmt.Fprintf(out, "newest release: %s (this build, %q, is not a release build)\n", tag, opts.Current)
		if opts.Check {
			return nil
		}
		return fmt.Errorf("update: not a release build (version %q); install with scripts/install.sh or scripts/install.ps1", opts.Current)
	}

	if !opts.Check && u.goos == "windows" {
		_ = os.Remove(oldPath(u.exe))
	}

	switch {
	case current == latest:
		fmt.Fprintf(out, "pim %s is up to date\n", opts.Current)
		return nil
	case less(latest, current) && opts.Pre:
		fmt.Fprintf(out, "pim %s is newer than the newest release %s\n", opts.Current, tag)
		return nil
	case less(latest, current):
		fmt.Fprintf(out, "pim %s is newer than the latest stable release %s; add --pre to include pre-releases\n", opts.Current, tag)
		return nil
	case opts.Check && opts.Pre:
		fmt.Fprintf(out, "%s -> %s available; run pim update --pre\n", opts.Current, tag)
		return nil
	case opts.Check:
		fmt.Fprintf(out, "%s -> %s available; run pim update\n", opts.Current, tag)
		return nil
	}

	if err := u.apply(ctx, errOut, tag, opts.Current); err != nil {
		return fmt.Errorf("update to %s: %w", tag, err)
	}
	fmt.Fprintf(out, "Updated pim %s -> %s (%s)\n", opts.Current, tag, u.exe)
	return nil
}

type release struct {
	TagName string `json:"tag_name"`
	Draft   bool   `json:"draft"`
}

// latest returns the newest release tag. Without opts.Pre it is the release that
// GitHub marks as latest, and a dev tag there is refused.
func (u updater) latest(ctx context.Context, opts Options) (string, version, error) {
	url := u.apiBase + releasesPath + "/latest"
	if opts.Pre {
		url = u.apiBase + releasesPath + "?per_page=100"
	}
	body, err := u.get(ctx, url, opts.Current, maxReleaseList)
	if err != nil {
		return "", version{}, rateLimitError(err)
	}

	releases := make([]release, 1)
	target := any(&releases[0])
	if opts.Pre {
		target = &releases
	}
	if err := json.Unmarshal(body, target); err != nil {
		return "", version{}, fmt.Errorf("decode release: %w", err)
	}

	var tag string
	var newest version
	for _, r := range releases {
		v, ok := parseVersion(r.TagName)
		if !ok || r.Draft || !strings.HasPrefix(r.TagName, "v") {
			continue
		}
		if isDev := v[3] != 0; isDev && !opts.Pre {
			continue
		}
		if tag == "" || less(newest, v) {
			tag, newest = r.TagName, v
		}
	}
	if tag == "" {
		return "", version{}, errors.New("GitHub lists no usable release tag")
	}
	return tag, newest, nil
}

// apply downloads the release, verifies it, and swaps the binary.
func (u updater) apply(ctx context.Context, errOut io.Writer, tag, current string) error {
	base := u.downloadBase + "/" + tag + "/"
	checksums, err := u.get(ctx, base+checksumsFile, current, maxChecksums)
	if err != nil {
		return err
	}

	cosign, major, unsigned := u.findCosign(ctx)
	if unsigned == "" {
		if err := u.verifySignature(ctx, cosign, major, base, tag, current, checksums); err != nil {
			return err
		}
	}

	asset := fmt.Sprintf("pim_%s_%s.tar.gz", u.goos, u.goarch)
	if u.goos == "windows" {
		asset = fmt.Sprintf("pim_%s_%s.zip", u.goos, u.goarch)
	}
	want, err := checksumFor(checksums, asset)
	if err != nil {
		return err
	}
	archive, err := u.get(ctx, base+asset, current, maxArchive)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(archive)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, want) {
		return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", asset, want, got)
	}
	if unsigned != "" {
		fmt.Fprintf(errOut, "signature not checked: %s; the checksum matched\n", unsigned)
	}

	binary, err := extractBinary(archive, u.goos)
	if err != nil {
		return fmt.Errorf("extract %s: %w", asset, err)
	}
	return replaceExecutable(u.exe, binary, u.goos)
}

// findCosign returns the path and major version of a cosign that starts, or the
// reason there is none. A version manager can put a cosign on PATH that only
// prints an error.
func (u updater) findCosign(ctx context.Context) (path string, major int, missing string) {
	path, err := u.lookPath("cosign")
	if err != nil {
		return "", 0, "cosign is not on PATH"
	}
	output, err := u.runCosign(ctx, path, "version")
	if err != nil {
		reason := err.Error()
		if line, _, _ := strings.Cut(strings.TrimSpace(string(output)), "\n"); line != "" {
			reason += ": " + strings.TrimSpace(line)
		}
		return "", 0, fmt.Sprintf("%s does not run (%s)", path, reason)
	}
	return path, cosignMajor(output), ""
}

var reCosignVersion = regexp.MustCompile(`(?m)^GitVersion:\s*v(\d+)\.`)

// cosignMajor reads the output of cosign version. It returns 0 when the output
// names no release version.
func cosignMajor(output []byte) int {
	match := reCosignVersion.FindSubmatch(output)
	if match == nil {
		return 0
	}
	major, err := strconv.Atoi(string(match[1]))
	if err != nil {
		return 0
	}
	return major
}

// verifySignature checks the checksum file against its Sigstore bundle.
func (u updater) verifySignature(ctx context.Context, cosign string, major int, base, tag, current string, checksums []byte) error {
	bundle, err := u.get(ctx, base+bundleFile, current, maxChecksums)
	var status *statusError
	if errors.As(err, &status) && status.code == http.StatusNotFound {
		return fmt.Errorf("release %s has no signature bundle: %w", tag, err)
	}
	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "pim-update-*")
	if err != nil {
		return fmt.Errorf("create signature directory: %w", err)
	}
	defer os.RemoveAll(dir)
	checksumsPath, bundlePath := filepath.Join(dir, checksumsFile), filepath.Join(dir, bundleFile)
	if err := errors.Join(os.WriteFile(checksumsPath, checksums, 0o600), os.WriteFile(bundlePath, bundle, 0o600)); err != nil {
		return fmt.Errorf("write signature files: %w", err)
	}

	if output, err := u.runCosign(ctx, cosign, cosignArgs(major, tag, bundlePath, checksumsPath)...); err != nil {
		return fmt.Errorf("signature check: %w\n%s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// cosignArgs names the exact certificate identity of tag, so a checksum file that
// was signed for another release fails. Early cosign 2.4 reads the bundle only with
// --new-bundle-format, and cosign 3 deprecates that flag.
func cosignArgs(major int, tag, bundle, checksums string) []string {
	args := []string{"verify-blob"}
	if major == 1 || major == 2 {
		args = append(args, "--new-bundle-format")
	}
	return append(args,
		"--bundle", bundle,
		"--certificate-identity", "https://github.com/jeircul/pim/.github/workflows/release.yml@refs/tags/"+tag,
		"--certificate-oidc-issuer", "https://token.actions.githubusercontent.com",
		checksums,
	)
}

// checksumFor returns the SHA-256 that the checksum file lists for asset.
func checksumFor(checksums []byte, asset string) (string, error) {
	for line := range strings.Lines(string(checksums)) {
		if fields := strings.Fields(line); len(fields) == 2 && fields[1] == asset {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("no checksum for %s in %s", asset, checksumsFile)
}

// statusError is an HTTP response other than 200.
type statusError struct {
	url    string
	code   int
	header http.Header
}

func (e *statusError) Error() string {
	return fmt.Sprintf("GET %s: HTTP %d", e.url, e.code)
}

func (u updater) get(ctx context.Context, url, current string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", "pim/"+current)
	if strings.HasPrefix(url, u.apiBase+"/") {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{url: url, code: resp.StatusCode, header: resp.Header}
	}
	data, err := readCapped(resp.Body, limit)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	return data, nil
}

// rateLimitError explains a refusal by the anonymous GitHub API rate limit. It
// returns any other error unchanged.
func rateLimitError(err error) error {
	var status *statusError
	if !errors.As(err, &status) || status.header.Get("X-RateLimit-Remaining") != "0" {
		return err
	}
	if status.code != http.StatusForbidden && status.code != http.StatusTooManyRequests {
		return err
	}
	retry := "later"
	if reset, parseErr := strconv.ParseInt(status.header.Get("X-RateLimit-Reset"), 10, 64); parseErr == nil {
		retry = "after " + time.Unix(reset, 0).Format("15:04")
	}
	return fmt.Errorf("GitHub API rate limit reached; retry %s, or use the install script from the README: %w", retry, err)
}
