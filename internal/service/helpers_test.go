package service_test

import (
	"bytes"
	"encoding/json"
	"io"
)

var bytesContains = bytes.Contains

func jsonDecode(r io.Reader, v any) { json.NewDecoder(r).Decode(v) }

func containsStr(b []byte, s string) bool { return bytesContains(b, []byte(s)) }
