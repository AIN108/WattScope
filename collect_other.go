//go:build !windows || !amd64

package main

import "errors"

type collector struct{}

func newCollector() *collector  { return &collector{} }
func (*collector) read() sample { return sample{} }
func (*collector) close()       {}
func startSensors() string      { return "" }
func needsSensorProgram() bool  { return false }
func launch(string) error       { return errors.New("Windows x64 required") }
