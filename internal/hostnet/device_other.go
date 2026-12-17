//go:build !windows && !linux

package hostnet

import "errors"

var unsupported = errors.New("system TUN is supported on Windows and Linux only")

func Detect(string, bool) (Exit, error) { return Exit{}, unsupported }
func Open() (Device, error)             { return nil, unsupported }
