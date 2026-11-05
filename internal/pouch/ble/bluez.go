package ble

import (
	"context"

	"github.com/canonical/golioth-gateway/internal/bluez"
)

// This file is the BlueZ seam: the behavioral interfaces the session and
// transport depend on, together with the bluez-backed implementations of them.
// The interfaces are what let the tests substitute in-memory fakes.

// characteristic is a single GATT characteristic: the session reads from it,
// writes to it, and subscribes for notifications.
type characteristic interface {
	UUID() bluez.UUID
	MTU(ctx context.Context) (int, error)
	Write(ctx context.Context, data []byte) error
	OnNotify(fn func([]byte))
	Subscribe(ctx context.Context) error
	Unsubscribe(ctx context.Context) error
}

// gattService is a discovered GATT service that can enumerate its
// characteristics.
type gattService interface {
	UUID() bluez.UUID
	DiscoverCharacteristics(ctx context.Context) ([]characteristic, error)
}

// connection is a live link to a peripheral: its address, a signal for when it
// drops, teardown, and on-demand service discovery.
type connection interface {
	Address() string
	Done() <-chan struct{}
	Disconnect(ctx context.Context) error
	DiscoverServices(ctx context.Context) ([]gattService, error)
}

// scanner drives peripheral discovery and surfaces connect/disconnect events.
type scanner interface {
	OnConnect(fn func(connection))
	OnDisconnect(fn func(connection, error))
	StartScan(ctx context.Context, filter bluez.ScanFilter) error
	StopScan(ctx context.Context) error
}

// --- bluez-backed implementations ---

// bluezService adapts *bluez.Service to gattService.
type bluezService struct{ *bluez.Service }

func (s bluezService) DiscoverCharacteristics(ctx context.Context) ([]characteristic, error) {
	chars, err := s.Service.DiscoverCharacteristics(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]characteristic, len(chars))
	for i, c := range chars {
		out[i] = c // *bluez.Characteristic satisfies characteristic
	}
	return out, nil
}

// bluezConn adapts *bluez.Connection to connection.
type bluezConn struct{ *bluez.Connection }

func (c bluezConn) Address() string { return string(c.Connection.Device().Address()) }

func (c bluezConn) DiscoverServices(ctx context.Context) ([]gattService, error) {
	svcs, err := c.Connection.DiscoverServices(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]gattService, len(svcs))
	for i, s := range svcs {
		out[i] = bluezService{Service: s}
	}
	return out, nil
}

// bluezAdapter adapts *bluez.Adapter to scanner.
type bluezAdapter struct{ *bluez.Adapter }

func (a bluezAdapter) OnConnect(fn func(connection)) {
	a.Adapter.OnConnect(func(c *bluez.Connection) { fn(bluezConn{Connection: c}) })
}

func (a bluezAdapter) OnDisconnect(fn func(connection, error)) {
	a.Adapter.OnDisconnect(func(c *bluez.Connection, err error) { fn(bluezConn{Connection: c}, err) })
}
