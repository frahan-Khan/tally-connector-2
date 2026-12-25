//go:build windows && embedagent

package main

import _ "embed"

// embeddedAgent is the agent this setup installs, built into it so that one file is the whole download.
// scripts/build-setup.ps1 puts tally-agent.exe here before building with -tags embedagent, and removes it after.
//
//go:embed tally-agent.exe
var embeddedAgent []byte
