//go:build windows && !embedagent

package main

// embeddedAgent is empty in a plain build: setup.Install refuses, and says to build with build-setup.ps1.
var embeddedAgent []byte
