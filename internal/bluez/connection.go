package bluez

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
)

// Connection represents an active BLE connection to a peripheral.
type Connection struct {
	adapter          *Adapter
	dbusConn         *dbus.Conn
	device           *Device
	path             dbus.ObjectPath
	onConnectOnce    sync.Once
	wasBonded        bool
	servicesResolved atomic.Bool
	done             chan struct{}
}

// Done returns a channel that is closed when the peripheral disconnects.
func (c *Connection) Done() <-chan struct{} {
	return c.done
}

// Disconnect tears down the BLE connection to the peripheral.
func (c *Connection) Disconnect(ctx context.Context) error {
	obj := c.dbusConn.Object(bluezService, c.path)
	if err := obj.CallWithContext(ctx, methodDeviceDisconnect, 0).Err; err != nil {
		return fmt.Errorf("disconnecting device: %w", err)
	}
	return nil
}

// Device returns the peripheral associated with this connection.
func (c *Connection) Device() *Device {
	return c.device
}

// DiscoverServices discovers all GATT services on the peripheral.
func (c *Connection) DiscoverServices(ctx context.Context) ([]*Service, error) {
	select {
	case <-c.done:
		return nil, fmt.Errorf("device disconnected")
	default:
	}

	obj := c.dbusConn.Object(bluezService, "/")
	result := make(map[dbus.ObjectPath]map[string]map[string]dbus.Variant)

	if err := obj.CallWithContext(ctx, methodGetManagedObjects, 0).Store(&result); err != nil {
		return nil, fmt.Errorf("getting managed objects: %w", err)
	}

	var services []*Service
	for path, interfaces := range result {
		props, ok := interfaces[bluezGattService]
		if !ok {
			continue
		}

		// Only include services belonging to this device.
		devicePath, _ := props["Device"].Value().(dbus.ObjectPath)
		if devicePath != c.path {
			continue
		}

		services = append(services, &Service{
			adapter:  c.adapter,
			dbusConn: c.dbusConn,
			path:     path,
			props:    props,
		})
	}

	return services, nil
}
