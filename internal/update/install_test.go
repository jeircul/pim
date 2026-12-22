package update

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExtractBinaryNeedsTheExactName(t *testing.T) {
	tests := []struct {
		goos    string
		archive []byte
	}{
		{"linux", tarGz(t, "completions/pim", "nested")},
		{"windows", zipped(t, "completions/pim.exe", "nested")},
		{"linux", []byte("not an archive")},
		{"windows", []byte("not an archive")},
	}
	for _, tc := range tests {
		if data, err := extractBinary(tc.archive, tc.goos); err == nil {
			t.Errorf("extractBinary(%s) = %q, want an error", tc.goos, data)
		}
	}
}

func TestExtractBinaryRefusesASymlink(t *testing.T) {
	archive := tarGzEntry(t, &tar.Header{Name: "pim", Linkname: "/bin/sh", Typeflag: tar.TypeSymlink}, "")
	if data, err := extractBinary(archive, "linux"); err == nil {
		t.Errorf("extractBinary of a symlink = %q, want an error", data)
	}
}

func TestReadCapped(t *testing.T) {
	if data, err := readCapped(strings.NewReader("abcd"), 4); err != nil || string(data) != "abcd" {
		t.Errorf("readCapped at the limit = %q, %v; want abcd", data, err)
	}
	if _, err := readCapped(bytes.NewReader([]byte("abcde")), 4); err == nil {
		t.Error("readCapped over the limit returned no error")
	}
}

func TestRenameAsideRestoresTheBinary(t *testing.T) {
	exe := writeExe(t, "pim.exe")
	if err := renameAside(exe, filepath.Join(filepath.Dir(exe), "missing")); err == nil {
		t.Fatal("renameAside with no new file returned no error")
	}
	assertFile(t, exe, oldContent)
	assertDir(t, exe, "pim.exe")
}

func TestReplaceExecutableNamesAReadOnlyDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ignores directory mode bits")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	exe := writeExe(t, "pim")
	dir := filepath.Dir(exe)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	err := replaceExecutable(exe, []byte("new"), "linux")
	if err == nil || !strings.Contains(err.Error(), "no write permission in "+dir) {
		t.Errorf("replaceExecutable error = %v, want one that names %s", err, dir)
	}
	assertFile(t, exe, oldContent)
}
