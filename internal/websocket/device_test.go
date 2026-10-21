package websocket

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"file_fire/internal/dto"
	"file_fire/internal/storage"
)

func traits(t *testing.T, js string) *dto.DeviceTraits {
	var d dto.DeviceTraits
	if err := json.Unmarshal([]byte(js), &d); err != nil {
		t.Fatal(err)
	}
	return &d
}

const goodTraits = `{"user_agent":"UA","language":"zh-CN","languages":["zh-CN","en"],"time_zone":"Asia/Shanghai",
	"screen":{"width":1920,"height":1080,"color_depth":24},"device_pixel_ratio":2,"hardware_concurrency":8,"platform":"MacIntel"}`

func TestDeviceHash(t *testing.T) {
	dir := t.TempDir()
	d, err := storage.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	h := &Hub{files: d}
	h1, err := h.deviceHash(traits(t, goodTraits))
	if err != nil || len(h1) != 64 {
		t.Fatalf("hash %q %v", h1, err)
	}
	// Normalisation: language case does not matter; other traits do.
	h2, _ := h.deviceHash(traits(t, `{"user_agent":"UA","language":"ZH-cn","languages":["zh-cn","EN"],"time_zone":"Asia/Shanghai",
		"screen":{"width":1920,"height":1080,"color_depth":24},"device_pixel_ratio":2,"hardware_concurrency":8,"platform":"MacIntel"}`))
	if h2 != h1 {
		t.Fatal("normalised traits must hash equally")
	}
	h3, _ := h.deviceHash(traits(t, `{"user_agent":"UA","language":"zh-CN","languages":[],"time_zone":"UTC",
		"screen":{"width":1920,"height":1080,"color_depth":24},"device_pixel_ratio":2,"hardware_concurrency":null,"platform":null}`))
	if h3 == "" || h3 == h1 {
		t.Fatal("null optional traits are valid and distinct")
	}
	for name, js := range map[string]string{
		"missing platform": `{"user_agent":"UA","language":"zh","languages":[],"time_zone":"UTC","screen":{"width":1,"height":1,"color_depth":24},"device_pixel_ratio":1,"hardware_concurrency":4}`,
		"missing screen":   `{"user_agent":"UA","language":"zh","languages":[],"time_zone":"UTC","device_pixel_ratio":1,"hardware_concurrency":4,"platform":null}`,
		"negative width":   `{"user_agent":"UA","language":"zh","languages":[],"time_zone":"UTC","screen":{"width":-1,"height":1,"color_depth":24},"device_pixel_ratio":1,"hardware_concurrency":4,"platform":null}`,
		"fractional cores": `{"user_agent":"UA","language":"zh","languages":[],"time_zone":"UTC","screen":{"width":1,"height":1,"color_depth":24},"device_pixel_ratio":1,"hardware_concurrency":1.5,"platform":null}`,
		"zero dpr":         `{"user_agent":"UA","language":"zh","languages":[],"time_zone":"UTC","screen":{"width":1,"height":1,"color_depth":24},"device_pixel_ratio":0,"hardware_concurrency":4,"platform":null}`,
		"platform number":  `{"user_agent":"UA","language":"zh","languages":[],"time_zone":"UTC","screen":{"width":1,"height":1,"color_depth":24},"device_pixel_ratio":1,"hardware_concurrency":4,"platform":5}`,
	} {
		if _, err := h.deviceHash(traits(t, js)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := h.deviceHash(nil); err == nil {
		t.Fatal("missing device accepted")
	}
	// Same key after restart → same hash.
	d.Close()
	d2, err := storage.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if h, _ := (&Hub{files: d2}).deviceHash(traits(t, goodTraits)); h != h1 {
		t.Fatal("hash changed across restart")
	}
}
