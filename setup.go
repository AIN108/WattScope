package main

import (
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"unicode/utf16"
)

//go:embed scripts/setup-lhm.ps1
var setupScript string

// encodedSetup is the setup script as a PowerShell -EncodedCommand argument, so
// that nothing elevated is read from a file other programs could change.
func encodedSetup() string {
	u := utf16.Encode([]rune(strings.TrimPrefix(setupScript, "\ufeff")))
	b := make([]byte, 2*len(u))
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[2*i:], v)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// webServerEnabled reads LibreHardwareMonitor's settings file contents.
func webServerEnabled(config []byte) bool {
	return strings.Contains(string(config), `key="runWebServerMenuItem" value="true"`)
}

func yes(answer string) bool {
	a := strings.ToLower(strings.TrimSpace(answer))
	return a == "y" || a == "yes"
}
