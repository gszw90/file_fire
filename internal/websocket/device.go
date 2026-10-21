package websocket

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	apperr "file_fire/internal/errors"
)

const maxDeviceIDLen = 64

// deviceHash validates the browser's random device id (kept in localStorage)
// and returns its HMAC-SHA256, so the raw id is never stored.
func (h *Hub) deviceHash(deviceID string) (string, error) {
	if deviceID == "" || len(deviceID) > maxDeviceIDLen {
		return "", apperr.ErrInvalid("设备信息无效")
	}
	m := hmac.New(sha256.New, h.files.DeviceKey)
	m.Write([]byte(deviceID))
	return hex.EncodeToString(m.Sum(nil)), nil
}
