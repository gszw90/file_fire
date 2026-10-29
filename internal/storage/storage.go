// Package storage owns the exclusive data directory: process lock, device
// key and the rooms/ file tree, accessed only through os.Root (no symlink or
// ".." escape).
package storage

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"syscall"

	"file_fire/internal/model"
)

type Files struct {
	path      string
	lock      *os.File
	Rooms     *os.Root // rooms/<room_id>/<attachment_id>
	DeviceKey []byte
}

const (
	dirPerm  = 0o700
	filePerm = 0o600
)

func Open(dir string) (*Files, error) {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, fmt.Errorf("data_dir: %w", err)
	}
	if err := os.Chmod(dir, dirPerm); err != nil {
		return nil, fmt.Errorf("data_dir: %w", err)
	}
	// A held flock (not mere file existence) proves another live process.
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, filePerm)
	if err != nil {
		return nil, fmt.Errorf("data_dir not writable: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("data_dir %s is in use by another process: %w", dir, err)
	}
	d := &Files{path: dir, lock: lock}
	if d.DeviceKey, err = loadDeviceKey(dir); err != nil {
		d.Close()
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "rooms"), dirPerm); err != nil {
		d.Close()
		return nil, err
	}
	if d.Rooms, err = os.OpenRoot(filepath.Join(dir, "rooms")); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func loadDeviceKey(dir string) ([]byte, error) {
	keyPath := filepath.Join(dir, "device.key")
	key, err := os.ReadFile(keyPath)
	if err == nil {
		if len(key) != 32 {
			return nil, fmt.Errorf("device.key must be 32 bytes, has %d", len(key))
		}
		return key, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	// Generating a new key for an existing database would silently void bans.
	if _, err := os.Stat(filepath.Join(dir, "store.sqlite")); err == nil {
		return nil, errors.New("device.key is missing but store.sqlite exists; restore device.key before starting")
	}
	key = make([]byte, 32)
	_, err = rand.Read(key)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, filePerm)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return key, f.Close()
}

func (d *Files) DBPath() string { return filepath.Join(d.path, "store.sqlite") }

func (d *Files) Close() {
	if d.Rooms != nil {
		d.Rooms.Close()
	}
	if d.lock != nil {
		d.lock.Close() // releases the flock
	}
}

// AttachmentPath is the file of an attachment inside the rooms root. IDs are
// server-generated base64url strings.
func AttachmentPath(roomID, attachmentID string) string { return path.Join(roomID, attachmentID) }
func tmpDir(roomID string) string                       { return path.Join(roomID, ".tmp") }

// CreateTemp creates an exclusive temp file for an upload in the room.
func (d *Files) CreateTemp(roomID string) (*os.File, string, error) {
	if err := d.Rooms.MkdirAll(tmpDir(roomID), dirPerm); err != nil {
		return nil, "", err
	}
	name := path.Join(tmpDir(roomID), model.NewID())
	f, err := d.Rooms.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, filePerm)
	return f, name, err
}

// Publish renames a fully synced temp file into place and syncs the directory.
func (d *Files) Publish(tmpName, roomID, attachmentID string) error {
	if err := d.Rooms.Rename(tmpName, AttachmentPath(roomID, attachmentID)); err != nil {
		return err
	}
	dir, err := d.Rooms.Open(roomID)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (d *Files) OpenAttachment(roomID, attachmentID string) (*os.File, error) {
	return d.Rooms.Open(AttachmentPath(roomID, attachmentID))
}

// Remove deletes one file; a missing file is not an error.
func (d *Files) Remove(name string) error {
	err := d.Rooms.Remove(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (d *Files) RemoveRoom(roomID string) error { return d.Rooms.RemoveAll(roomID) }

// SyncAndClose flushes a written file to stable storage.
func SyncAndClose(file *os.File) error {
	err := file.Sync()
	return errors.Join(err, file.Close())
}
