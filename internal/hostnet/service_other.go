//go:build !windows

package hostnet

import (
	"context"
	"errors"
)

func OpenManaged(context.Context, string) (Device, error) { return Open() }
func ServiceStatus() *ServiceView                         { return nil }
func ChangeService(string) error                          { return errors.New("TUN service management requires Windows") }
func ServiceCommand([]string) (bool, error)               { return false, nil }
