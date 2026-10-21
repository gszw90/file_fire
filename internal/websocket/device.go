package websocket

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"

	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
)

const maxTraitLen = 512

// deviceHash validates traits and returns HMAC-SHA256 over a canonical form.
func (h *Hub) deviceHash(t *dto.DeviceTraits) (string, error) {
	bad := apperr.ErrInvalid("设备信息无效")
	if t == nil || t.UserAgent == nil || t.Language == nil || t.Languages == nil || t.TimeZone == nil ||
		t.Screen == nil || t.Screen.Width == nil || t.Screen.Height == nil || t.Screen.ColorDepth == nil ||
		t.DevicePixelRatio == nil || t.HardwareConcurrency == nil || t.Platform == nil {
		return "", bad
	}
	strs := append([]string{*t.UserAgent, *t.Language, *t.TimeZone}, *t.Languages...)
	if len(*t.Languages) > 32 {
		return "", bad
	}
	for _, v := range strs {
		if len(v) > maxTraitLen {
			return "", bad
		}
	}
	nonNegInt := func(f float64) bool { return f >= 0 && f <= 1e6 && f == math.Trunc(f) }
	if !nonNegInt(*t.Screen.Width) || !nonNegInt(*t.Screen.Height) || !nonNegInt(*t.Screen.ColorDepth) {
		return "", bad
	}
	if dpr := *t.DevicePixelRatio; math.IsNaN(dpr) || dpr <= 0 || dpr > 100 {
		return "", bad
	}
	var hc *float64
	if err := json.Unmarshal(t.HardwareConcurrency, &hc); err != nil || (hc != nil && (!nonNegInt(*hc) || *hc < 1)) {
		return "", bad
	}
	var platform *string
	if err := json.Unmarshal(t.Platform, &platform); err != nil || (platform != nil && len(*platform) > maxTraitLen) {
		return "", bad
	}
	canon, _ := json.Marshal([]any{
		strings.TrimSpace(*t.UserAgent), strings.ToLower(*t.Language), lower(*t.Languages), *t.TimeZone,
		*t.Screen.Width, *t.Screen.Height, *t.Screen.ColorDepth, *t.DevicePixelRatio, hc, platform,
	})
	m := hmac.New(sha256.New, h.files.DeviceKey)
	m.Write(canon)
	return hex.EncodeToString(m.Sum(nil)), nil
}

func lower(v []string) []string {
	out := make([]string, len(v))
	for i, s := range v {
		out[i] = strings.ToLower(s)
	}
	return out
}
