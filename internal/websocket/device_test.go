package websocket

import (
	"path/filepath"
	"strings"
	"testing"

	"file_fire/internal/storage"
)

func TestDeviceHash(t *testing.T) {
	dir := t.TempDir()
	d, err := storage.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	h := &Hub{files: d}
	h1, err := h.deviceHash("dev-1")
	if err != nil || len(h1) != 64 {
		t.Fatalf("hash %q %v", h1, err)
	}
	// Identical devices and browsers differ by their random device id.
	if h2, _ := h.deviceHash("dev-2"); h2 == "" || h2 == h1 {
		t.Fatal("different device ids must hash differently")
	}
	for name, id := range map[string]string{"empty": "", "too long": strings.Repeat("x", maxDeviceIDLen+1)} {
		if _, err := h.deviceHash(id); err == nil {
			t.Errorf("%s device id accepted", name)
		}
	}
	// Same key after restart → same hash.
	d.Close()
	d2, err := storage.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if h, _ := (&Hub{files: d2}).deviceHash("dev-1"); h != h1 {
		t.Fatal("hash changed across restart")
	}
}
