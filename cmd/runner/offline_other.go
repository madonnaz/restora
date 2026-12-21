//go:build !linux

package main

import "errors"

func offline() error { return errors.New("sandbox needs a Linux container") }
