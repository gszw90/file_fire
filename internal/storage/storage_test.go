package storage

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestStorageExclusiveDataDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.DeviceKey) != 32 {
		t.Fatalf("device key len %d", len(d.DeviceKey))
	}
	for p, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "device.key"): 0o600} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != want {
			t.Fatalf("%s perm %v want %v (%v)", p, fi.Mode().Perm(), want, err)
		}
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("second owner of the data dir must fail")
	}
	key := d.DeviceKey
	d.Close()
	d2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(key, d2.DeviceKey) {
		t.Fatal("device key must be reused across restarts")
	}
	d2.Close()

	// An existing database without its key must not get a fresh key.
	os.Remove(filepath.Join(dir, "device.key"))
	os.WriteFile(filepath.Join(dir, "store.sqlite"), nil, 0o600)
	if _, err := Open(dir); err == nil {
		t.Fatal("missing device.key with existing store must fail")
	}
}

func TestStorageUnwritableDir(t *testing.T) {
	parent := t.TempDir()
	os.Chmod(parent, 0o500)
	t.Cleanup(func() { os.Chmod(parent, 0o700) })
	if _, err := Open(filepath.Join(parent, "data")); err == nil {
		t.Fatal("unwritable data dir must fail")
	}
}

func TestStorageRejectsSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600)
	if err := os.Symlink(outside, filepath.Join(dir, "rooms", "evil")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OpenAttachment("evil", "secret"); err == nil {
		t.Fatal("symlink escape must be rejected")
	}
	if err := d.RemoveRoom("evil"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, "secret")); err != nil {
		t.Fatal("removing a room must not follow symlinks")
	}
}
