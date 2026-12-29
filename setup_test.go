package main

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestEncodedSetup(t *testing.T) {
	b, err := base64.StdEncoding.DecodeString(encodedSetup())
	if err != nil {
		t.Fatal(err)
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	s := string(utf16.Decode(u))
	if strings.HasPrefix(s, "\ufeff") || !strings.Contains(s, "function Set-LhmConfig") {
		t.Fatal("script damaged")
	}
	// ShellExecute rejects longer parameter strings.
	if n := len(encodedSetup()); n > 30000 {
		t.Fatal("command line too long", n)
	}
}
func TestSetupAnswers(t *testing.T) {
	if !yes(" Y\r\n") || yes("") || yes("n\n") {
		t.Fatal("answer")
	}
	if !webServerEnabled([]byte(`<add key="runWebServerMenuItem" value="true" />`)) || webServerEnabled(nil) {
		t.Fatal("config")
	}
}
