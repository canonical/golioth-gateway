package bluez

import (
	"fmt"
	"sync"

	"github.com/godbus/dbus/v5"
)

// Characteristic represents a GATT characteristic on a remote peripheral.
type Characteristic struct {
	dbusConn    *dbus.Conn
	adapter     *Adapter
	obj         dbus.BusObject
	path        dbus.ObjectPath
	props       map[string]dbus.Variant
	notifyMu    sync.RWMutex
	onNotify    func([]byte)
	writeMu     sync.Mutex
	readMu      sync.Mutex
	subscribeMu sync.Mutex
}

// UUID returns the UUID of the characteristic.
func (c *Characteristic) UUID() UUID {
	uuid, _ := c.props["UUID"].Value().(string)
	return UUID(uuid)
}

// Read reads the current value of the characteristic.
func (c *Characteristic) Read() ([]byte, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	var value []byte
	if err := c.obj.Call(methodCharRead, 0, map[string]interface{}{}).Store(&value); err != nil {
		return nil, fmt.Errorf("reading characteristic: %w", err)
	}
	return value, nil
}

// Write sends an ATT Write Command (write-without-response). This transport
// carries its data over writes-without-response plus notifications, with
// reliability layered on top via sliding-window ACKs; a write-with-response
// would turn the peer's expected transient errors (e.g. an ACK arriving before
// the peer is ready for it) into fatal ATT errors.
func (c *Characteristic) Write(data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	opts := map[string]interface{}{"type": "command"}
	if err := c.obj.Call(methodCharWrite, 0, data, opts).Err; err != nil {
		return fmt.Errorf("writing characteristic: %w", err)
	}
	return nil
}

// Subscribe enables notifications for the characteristic.
// The handler registered with OnNotify will be called when the value changes.
func (c *Characteristic) Subscribe() error {
	c.subscribeMu.Lock()
	defer c.subscribeMu.Unlock()

	if err := c.obj.Call(methodCharStartNotify, 0).Err; err != nil {
		return fmt.Errorf("starting notifications: %w", err)
	}

	c.adapter.registerCharacteristic(c)

	return nil
}

// Unsubscribe disables notifications for the characteristic.
func (c *Characteristic) Unsubscribe() error {
	if err := c.obj.Call(methodCharStopNotify, 0).Err; err != nil {
		return fmt.Errorf("stopping notifications: %w", err)
	}

	c.adapter.unregisterCharacteristic(c)

	return nil
}

// OnNotify registers a callback that is called when the characteristic value
// changes via notification.
func (c *Characteristic) OnNotify(fn func([]byte)) {
	c.notifyMu.Lock()
	c.onNotify = fn
	c.notifyMu.Unlock()
}

// handleNotify is called by the adapter's signal dispatcher when a
// PropertiesChanged signal is received for this characteristic.
func (c *Characteristic) handleNotify(changed map[string]dbus.Variant) {
	c.notifyMu.RLock()
	fn := c.onNotify
	c.notifyMu.RUnlock()

	if fn == nil {
		return
	}

	valueVariant, ok := changed["Value"]
	if !ok {
		return
	}

	value, ok := valueVariant.Value().([]byte)
	if !ok {
		return
	}

	fn(value)
}
