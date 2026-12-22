package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const maxBinarySize = 200 << 20

// extractBinary returns the pim executable at the root of a release archive.
func extractBinary(archive []byte, goos string) ([]byte, error) {
	if goos == "windows" {
		return extractZip(archive, "pim.exe")
	}
	return extractTarGz(archive, "pim")
}

func extractTarGz(archive []byte, name string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("no %s in the archive", name)
		}
		if err != nil {
			return nil, fmt.Errorf("read archive: %w", err)
		}
		if header.Name == name && header.Typeflag == tar.TypeReg {
			return readCapped(tr, maxBinarySize)
		}
	}
}

func extractZip(archive []byte, name string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	for _, file := range zr.File {
		if file.Name != name || !file.Mode().IsRegular() {
			continue
		}
		r, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("read archive: %w", err)
		}
		defer r.Close()
		return readCapped(r, maxBinarySize)
	}
	return nil, fmt.Errorf("no %s in the archive", name)
}

// readCapped reads all of r, and fails when it holds more than limit bytes.
func readCapped(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("larger than the limit of %d bytes", limit)
	}
	return data, nil
}

// replaceExecutable swaps exe for a new file with the content data. It never
// writes into exe, because the running process uses that file.
func replaceExecutable(exe string, data []byte, goos string) error {
	info, err := os.Stat(exe)
	if err != nil {
		return fmt.Errorf("read current binary: %w", err)
	}
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".pim-update-*")
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("no write permission in %s: %w", dir, err)
	}
	if err != nil {
		return fmt.Errorf("create new binary: %w", err)
	}
	defer os.Remove(tmp.Name())

	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Chmod(info.Mode().Perm()), tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("write new binary: %w", err)
	}

	if goos == "windows" {
		return renameAside(exe, tmp.Name())
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		return fmt.Errorf("install new binary: %w", err)
	}
	return nil
}

// renameAside moves exe to its .old name and tmp to exe. Windows can rename a
// running executable, but it cannot overwrite or delete one.
func renameAside(exe, tmp string) error {
	old := oldPath(exe)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("move the current binary aside (close other pim windows and retry): %w", err)
	}
	if err := os.Rename(tmp, exe); err != nil {
		return fmt.Errorf("install new binary: %w", errors.Join(err, os.Rename(old, exe)))
	}
	return nil
}

func oldPath(exe string) string { return exe + ".old" }
