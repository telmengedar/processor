package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteAcceptsARealDirectoryWhereAJunctionWouldHaveBeenRefused(t *testing.T) {
	t.Parallel()

	w, dir := openRun(t)
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}

	if _, err := w.Write(context.Background(), dir, "assets/style.css", "body{}"); err != nil {
		t.Fatalf("Write: %v — an ordinary directory of the same name is legitimate and must not be refused", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "assets", "style.css")); err != nil {
		t.Fatalf("Stat the nested file: %v", err)
	}
}

func TestWriteRefusesTheNullDeviceInsteadOfDiscardingTheBytesAndReportingSuccess(t *testing.T) {
	t.Parallel()

	w, dir := openRun(t)
	assertRejected(t, w, dir, "NUL", "sixsix", "path resolves outside the working directory")
}

func TestWriteRefusesTheNullDeviceReachedThroughASubdirectory(t *testing.T) {
	t.Parallel()

	w, dir := openRun(t)
	assertRejected(t, w, dir, "sub/NUL", "sixsix", "path resolves outside the working directory")
}

func TestWriteRefusesTheNullDeviceSpelledInLowerCase(t *testing.T) {
	t.Parallel()

	w, dir := openRun(t)
	assertRejected(t, w, dir, "nul", "sixsix", "path resolves outside the working directory")
}
