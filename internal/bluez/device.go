package bluez

import (
	"github.com/godbus/dbus/v5"
)

// Device represents a remote BLE peripheral.
type Device struct {
	obj   dbus.BusObject
	props map[string]dbus.Variant
}

// Address returns the BLE address of the device.
func (d *Device) Address() Address {
	addr, _ := d.props["Address"].Value().(string)
	return Address(addr)
}

// Name returns the advertised name of the device.
func (d *Device) Name() string {
	name, _ := d.props["Name"].Value().(string)
	return name
}
