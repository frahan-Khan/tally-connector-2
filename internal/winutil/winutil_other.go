//go:build !windows

package winutil

import (
	"errors"
	"time"
)

type Instance struct{ stop chan struct{} }

var ErrRunning = errors.New("the agent is already running")

func Acquire() (*Instance, error) { return &Instance{stop: make(chan struct{})}, nil }
func (i *Instance) WaitStop()     { <-i.stop }
func (i *Instance) Close()        {}
func Running() bool               { return false }

func StopAgent(string, time.Duration) bool          { return true }
func VerifySignature(string) error                  { return errors.New("signatures are only checked on Windows") }
func AttachParentConsole()                          {}
func ConfirmBox(string, string, time.Duration) bool { return false }
