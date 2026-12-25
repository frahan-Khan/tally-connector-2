//go:build !windows

package main

import "errors"

func isService() bool { return false }
func runService()     {}

func installService() error   { return errors.New("the service is only available on Windows") }
func uninstallService() error { return errors.New("the service is only available on Windows") }
