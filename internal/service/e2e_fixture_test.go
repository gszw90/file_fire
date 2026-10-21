package service

import (
	"context"
	"file_fire/internal/config"
	"file_fire/internal/db"
	"file_fire/internal/model"
	"file_fire/internal/storage"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
)

// TestE2EFixture is test-only; the production binary contains no mutation hook.
func TestE2EFixture(t *testing.T) {
	cfgPath, room, mode := os.Getenv("FILE_FIRE_E2E_CONFIG"), os.Getenv("FILE_FIRE_E2E_ROOM_ID"), os.Getenv("FILE_FIRE_E2E_MODE")
	if cfgPath == "" || room == "" || mode == "" {
		t.Skip("explicit isolated E2E fixture inputs are required")
	}
	if !filepath.IsAbs(cfgPath) {
		t.Fatal("FILE_FIRE_E2E_CONFIG must be absolute")
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyE2EFixture(t.Context(), cfg, room, mode); err != nil {
		t.Fatal(err)
	}
}

func applyE2EFixture(_ context.Context, cfg config.Config, room, mode string) error {
	if room == "" || (mode != "expired_empty" && mode != "expired_ban") {
		return fmt.Errorf("invalid room or fixture mode")
	}
	marker, err := os.Lstat(filepath.Join(cfg.DataDir, ".e2e-fixture"))
	if err != nil {
		return fmt.Errorf("isolated .e2e-fixture marker required: %w", err)
	}
	if !marker.Mode().IsRegular() {
		return fmt.Errorf("fixture marker must be a regular file")
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "store.sqlite")); err != nil {
		return fmt.Errorf("existing fixture database required: %w", err)
	}
	data, err := storage.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	store, err := db.Open(data.DBPath())
	if err != nil {
		return err
	}
	defer db.Close(store)
	return store.Transaction(func(tx *gorm.DB) error {
		var r model.Room
		if err := tx.Where("id = ?", room).Take(&r).Error; err != nil {
			return err
		}
		if r.Status == model.RoomDestroying {
			return fmt.Errorf("room is already destroying")
		}
		if mode == "expired_empty" {
			if r.EmptySince == nil {
				return fmt.Errorf("room must already have an empty_since timestamp")
			}
			var online int64
			if err := tx.Model(&model.Member{}).Where("room_id = ? AND offline_since IS NULL", room).Count(&online).Error; err != nil {
				return err
			}
			if online != 0 {
				return fmt.Errorf("room still has online members")
			}
			return tx.Model(&model.Room{}).Where("id = ?", room).
				Update("empty_since", model.TS(time.Now().Add(-cfg.EmptyRetention-time.Minute))).Error
		}
		res := tx.Model(&model.Ban{}).Where("room_id = ?", room).Update("expires_at", model.TS(time.Now().Add(-time.Minute)))
		if res.Error == nil && res.RowsAffected == 0 {
			return fmt.Errorf("room has no bans to expire")
		}
		return res.Error
	})
}

func TestE2EFixtureRefusesUnmarkedOrLiveStore(t *testing.T) {
	cfg := config.Default(t.TempDir())
	data, err := storage.Open(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	store, err := db.Open(data.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(store)
	if err := applyE2EFixture(t.Context(), cfg, "selected-room", "expired_ban"); err == nil {
		t.Fatal("unmarked data directory was accepted")
	}
	if err := os.WriteFile(filepath.Join(cfg.DataDir, ".e2e-fixture"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyE2EFixture(t.Context(), cfg, "selected-room", "expired_ban"); err == nil {
		t.Fatal("live process lock was ignored")
	}
}
