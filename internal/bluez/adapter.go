package bluez

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
)

const (
	bluezService            = "org.bluez"
	bluezAgentManager       = "org.bluez.AgentManager1"
	bluezAdapter            = "org.bluez.Adapter1"
	bluezDevice             = "org.bluez.Device1"
	bluezAgent              = "org.bluez.Agent1"
	bluezGattService        = "org.bluez.GattService1"
	bluezGattCharacteristic = "org.bluez.GattCharacteristic1"
	bluezErrorRejected      = "org.bluez.Error.Rejected"

	dbusObjectManager     = "org.freedesktop.DBus.ObjectManager"
	dbusProperties        = "org.freedesktop.DBus.Properties"
	dbusPropertiesChanged = "org.freedesktop.DBus.Properties.PropertiesChanged"
	dbusInterfacesAdded   = "org.freedesktop.DBus.ObjectManager.InterfacesAdded"
	dbusInterfacesRemoved = "org.freedesktop.DBus.ObjectManager.InterfacesRemoved"

	methodGetManagedObjects  = "org.freedesktop.DBus.ObjectManager.GetManagedObjects"
	methodGetAll             = "org.freedesktop.DBus.Properties.GetAll"
	methodPropertiesGet      = "org.freedesktop.DBus.Properties.Get"
	methodRegisterAgent      = "org.bluez.AgentManager1.RegisterAgent"
	methodRequestDefault     = "org.bluez.AgentManager1.RequestDefaultAgent"
	methodSetDiscoveryFilter = "org.bluez.Adapter1.SetDiscoveryFilter"
	methodStartDiscovery     = "org.bluez.Adapter1.StartDiscovery"
	methodStopDiscovery      = "org.bluez.Adapter1.StopDiscovery"
	methodRemoveDevice       = "org.bluez.Adapter1.RemoveDevice"
	methodDeviceConnect      = "org.bluez.Device1.Connect"
	methodDeviceDisconnect   = "org.bluez.Device1.Disconnect"
	methodDevicePair         = "org.bluez.Device1.Pair"
	methodCharRead           = "org.bluez.GattCharacteristic1.ReadValue"
	methodCharWrite          = "org.bluez.GattCharacteristic1.WriteValue"
	methodCharStartNotify    = "org.bluez.GattCharacteristic1.StartNotify"
	methodCharStopNotify     = "org.bluez.GattCharacteristic1.StopNotify"

	agentPath       = dbus.ObjectPath("/com/golioth/pouchgateway/agent")
	agentCapability = "DisplayYesNo"
)

// Adapter represents the local BLE adapter. It is the entry point for all
// BLE operations. There is typically one adapter per system.
type Adapter struct {
	conn            *dbus.Conn
	adapterPath     dbus.ObjectPath
	adapterObj      dbus.BusObject
	securityLevel   SecurityLevel
	passkey         func(*Device, uint32) bool
	onConnect       func(*Connection)
	onDisconnect    func(*Connection, error)
	connMu          sync.RWMutex
	connections     map[dbus.ObjectPath]*Connection
	filter          ScanFilter
	charMu          sync.RWMutex
	characteristics map[dbus.ObjectPath]*Characteristic
	connectingMu    sync.Mutex
	connecting      map[dbus.ObjectPath]bool
	logger          *slog.Logger
}

// NewAdapter initializes the BLE adapter with the given options. The Adapter
// owns a private D-Bus connection (not the shared dbus.SystemBus), so Close
// releases only its own connection.
func NewAdapter(ctx context.Context, opts ...AdapterOption) (*Adapter, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, fmt.Errorf("connecting to system D-Bus: %w", err)
	}

	adapterPath, err := findAdapterPath(ctx, conn)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("finding BLE adapter: %w", err)
	}

	a := &Adapter{
		conn:            conn,
		adapterPath:     adapterPath,
		adapterObj:      conn.Object(bluezService, adapterPath),
		connections:     make(map[dbus.ObjectPath]*Connection),
		characteristics: make(map[dbus.ObjectPath]*Characteristic),
		connecting:      make(map[dbus.ObjectPath]bool),
		logger:          slog.Default(),
	}

	for _, opt := range opts {
		opt(a)
	}

	if err := a.registerAgent(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("registering BLE agent: %w", err)
	}

	if err := a.registerSignalMatches(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("subscribing to D-Bus signals: %w", err)
	}

	return a, nil
}

// Close releases the adapter's D-Bus connection.
func (a *Adapter) Close() error {
	return a.conn.Close()
}

// OnConnect registers a callback that is called when a peripheral connects.
func (a *Adapter) OnConnect(fn func(*Connection)) {
	a.onConnect = fn
}

// OnDisconnect registers a callback that is called when a peripheral disconnects.
func (a *Adapter) OnDisconnect(fn func(*Connection, error)) {
	a.onDisconnect = fn
}

// StartScan begins scanning for peripherals matching the given filter.
// Discovered peripherals that match the filter are connected to automatically.
// Already-known devices matching the filter are connected to immediately. ctx
// bounds the scan and every connect/pair operation it drives.
func (a *Adapter) StartScan(ctx context.Context, filter ScanFilter) error {
	a.filter = filter

	filterMap := map[string]interface{}{
		"Transport": "le",
	}

	if err := a.adapterObj.CallWithContext(ctx, methodSetDiscoveryFilter, 0, filterMap).Err; err != nil {
		return fmt.Errorf("setting discovery filter: %w", err)
	}

	if err := a.adapterObj.CallWithContext(ctx, methodStartDiscovery, 0).Err; err != nil {
		return fmt.Errorf("starting discovery: %w", err)
	}

	// Begin dispatching D-Bus signals now that scanning has started, bound to
	// ctx. Signals that arrive before this channel is registered are dropped,
	// but that is harmless: discovery has only just begun, and connectKnownDevices
	// sweeps any peripherals BlueZ already knew about.
	ch := make(chan *dbus.Signal, 64)
	a.conn.Signal(ch)
	go a.dispatchSignals(ctx, ch)

	// Connect to any already-known devices that match the filter.
	go a.connectKnownDevices(ctx)

	return nil
}

// StopScan stops scanning for peripherals.
func (a *Adapter) StopScan(ctx context.Context) error {
	if err := a.adapterObj.CallWithContext(ctx, methodStopDiscovery, 0).Err; err != nil {
		return fmt.Errorf("stopping discovery: %w", err)
	}
	return nil
}

// findAdapterPath returns the D-Bus object path of the first available
// org.bluez.Adapter1 object.
func findAdapterPath(ctx context.Context, conn *dbus.Conn) (dbus.ObjectPath, error) {
	obj := conn.Object(bluezService, "/")
	result := make(map[dbus.ObjectPath]map[string]map[string]dbus.Variant)

	if err := obj.CallWithContext(ctx, methodGetManagedObjects, 0).Store(&result); err != nil {
		return "", fmt.Errorf("getting managed objects: %w", err)
	}

	for path, interfaces := range result {
		if _, ok := interfaces[bluezAdapter]; ok {
			return path, nil
		}
	}

	return "", errors.New("no BLE adapter found")
}

// registerSignalMatches registers for the D-Bus signals needed to track device
// connections and property changes. Dispatch begins in StartScan, bound to its
// ctx.
func (a *Adapter) registerSignalMatches() error {
	if err := a.conn.AddMatchSignal(
		dbus.WithMatchInterface(dbusObjectManager),
		dbus.WithMatchMember("InterfacesAdded"),
	); err != nil {
		return err
	}

	if err := a.conn.AddMatchSignal(
		dbus.WithMatchInterface(dbusObjectManager),
		dbus.WithMatchMember("InterfacesRemoved"),
	); err != nil {
		return err
	}

	if err := a.conn.AddMatchSignal(
		dbus.WithMatchInterface(dbusProperties),
		dbus.WithMatchMember("PropertiesChanged"),
	); err != nil {
		return err
	}

	return nil
}

// dispatchSignals processes incoming D-Bus signals and routes them to the
// appropriate handlers until ctx is cancelled or the signal channel closes.
func (a *Adapter) dispatchSignals(ctx context.Context, ch chan *dbus.Signal) {
	defer a.conn.RemoveSignal(ch)
	for {
		select {
		case <-ctx.Done():
			return
		case sig, ok := <-ch:
			if !ok {
				return
			}
			switch sig.Name {
			case dbusInterfacesAdded:
				a.handleInterfacesAdded(ctx, sig)
			case dbusInterfacesRemoved:
				a.handleInterfacesRemoved(ctx, sig)
			case dbusPropertiesChanged:
				a.handlePropertiesChanged(ctx, sig)
			}
		}
	}
}

// handleInterfacesAdded fires when BlueZ discovers a new object — e.g. a
// peripheral has been found during scanning.
func (a *Adapter) handleInterfacesAdded(ctx context.Context, sig *dbus.Signal) {
	if len(sig.Body) < 2 {
		return
	}

	path, ok := sig.Body[0].(dbus.ObjectPath)
	if !ok {
		return
	}

	// Only care about objects under our adapter path.
	if !strings.HasPrefix(string(path), string(a.adapterPath)) {
		return
	}

	interfaces, ok := sig.Body[1].(map[string]map[string]dbus.Variant)
	if !ok {
		return
	}

	props, ok := interfaces[bluezDevice]
	if !ok {
		return
	}

	if !a.deviceMatchesFilter(path, props) {
		return
	}

	connected, _ := props["Connected"].Value().(bool)
	if connected {
		a.handleDeviceConnected(ctx, path, props)
		return
	}

	a.tryConnect(ctx, path)
}

// handleInterfacesRemoved fires when a BlueZ object is removed — e.g. a
// peripheral has disconnected and its object has been cleaned up.
func (a *Adapter) handleInterfacesRemoved(ctx context.Context, sig *dbus.Signal) {
	if len(sig.Body) < 2 {
		return
	}

	path, ok := sig.Body[0].(dbus.ObjectPath)
	if !ok {
		return
	}

	interfaces, ok := sig.Body[1].([]string)
	if !ok {
		return
	}

	for _, iface := range interfaces {
		if iface == bluezDevice {
			a.handleDeviceDisconnected(ctx, path, nil)
			return
		}
	}
}

// handlePropertiesChanged fires when a property on a BlueZ object changes.
// It handles both device connection state changes and characteristic notifications.
func (a *Adapter) handlePropertiesChanged(ctx context.Context, sig *dbus.Signal) {
	if len(sig.Body) < 2 {
		return
	}

	iface, ok := sig.Body[0].(string)
	if !ok {
		return
	}

	changed, ok := sig.Body[1].(map[string]dbus.Variant)
	if !ok {
		return
	}

	switch iface {
	case bluezDevice:
		a.handleDevicePropertiesChanged(ctx, sig.Path, changed)
	case bluezGattCharacteristic:
		a.handleCharacteristicPropertiesChanged(sig.Path, changed)
	}
}

func (a *Adapter) handleDevicePropertiesChanged(ctx context.Context, path dbus.ObjectPath, changed map[string]dbus.Variant) {
	if connectedVariant, ok := changed["Connected"]; ok {
		connected, ok := connectedVariant.Value().(bool)
		if !ok {
			return
		}

		if connected {
			a.connectingMu.Lock()
			initiating := a.connecting[path]
			a.connectingMu.Unlock()
			// Skip if we issued Device1.Connect ourselves: BlueZ flips
			// Connected=true before that call returns, so pairing here would
			// collide with the in-flight connect (org.bluez.Error.InProgress).
			// connectDevice drives handleDeviceConnected after Connect returns.
			if !initiating {
				go func() {
					props, err := a.fetchDeviceProps(ctx, path)
					if err != nil {
						a.logger.Warn("fetch device props on connect", "path", path, "error", err)
						return
					}
					a.handleDeviceConnected(ctx, path, props)
				}()
			}
		} else {
			a.handleDeviceDisconnected(ctx, path, nil)
		}
	}

	if resolvedVariant, ok := changed["ServicesResolved"]; ok {
		resolved, ok := resolvedVariant.Value().(bool)
		if !ok || !resolved {
			return
		}
		a.connMu.RLock()
		conn, exists := a.connections[path]
		a.connMu.RUnlock()
		if !exists {
			return
		}
		conn.servicesResolved.Store(true)
		a.fireOnConnect(conn)
	}

	// Reconnect on the property changes the caller configured. RSSI fires
	// on essentially every advert (good for "re-evaluate intent on each
	// advert" patterns); ServiceData fires when the AD payload bytes
	// change. Adapter takes no opinion on which properties matter — the
	// caller declares via ScanFilter.ReconnectTriggers.
	for _, prop := range a.filter.ReconnectTriggers {
		if _, ok := changed[prop]; ok {
			a.tryConnect(ctx, path)
			break
		}
	}
}

func (a *Adapter) handleCharacteristicPropertiesChanged(path dbus.ObjectPath, changed map[string]dbus.Variant) {
	a.charMu.RLock()
	char, ok := a.characteristics[path]
	a.charMu.RUnlock()
	if !ok {
		return
	}
	char.handleNotify(changed)
}

// registerCharacteristic registers a characteristic with the adapter so that
// incoming PropertiesChanged signals are routed to its OnNotify handler.
func (a *Adapter) registerCharacteristic(c *Characteristic) {
	a.charMu.Lock()
	a.characteristics[c.path] = c
	a.charMu.Unlock()
}

// unregisterCharacteristic removes a characteristic from the adapter's routing table.
func (a *Adapter) unregisterCharacteristic(c *Characteristic) {
	a.charMu.Lock()
	delete(a.characteristics, c.path)
	a.charMu.Unlock()
}

// handleDeviceConnected creates a Connection, pairs if necessary, then calls
// the OnConnect callback. Pairing is performed before OnConnect so the caller
// always receives a fully secured connection.
func (a *Adapter) handleDeviceConnected(ctx context.Context, path dbus.ObjectPath, props map[string]dbus.Variant) {
	if !a.deviceMatchesFilter(path, props) {
		return
	}

	a.connMu.Lock()
	_, exists := a.connections[path]
	if exists {
		a.connMu.Unlock()
		return
	}

	device := &Device{
		obj:   a.conn.Object(bluezService, path),
		props: props,
	}

	conn := &Connection{
		adapter:  a,
		dbusConn: a.conn,
		device:   device,
		path:     path,
		done:     make(chan struct{}),
	}

	paired, _ := props["Paired"].Value().(bool)
	bonded, _ := props["Bonded"].Value().(bool)
	conn.wasBonded = paired || bonded

	a.connections[path] = conn
	a.connMu.Unlock()

	go func() {
		obj := a.conn.Object(bluezService, path)

		if !paired && !bonded && a.securityLevel >= SecurityLevel4 {
			if err := obj.CallWithContext(ctx, methodDevicePair, 0).Err; err != nil {
				a.removeConnection(path)
				return
			}
		}

		// Re-fetch properties — the snapshot from connect time may be stale,
		// especially after pairing. If services are already resolved, fire
		// onConnect now; otherwise it fires when ServicesResolved=true arrives.
		fresh := make(map[string]dbus.Variant)
		if err := obj.CallWithContext(ctx, methodGetAll, 0, bluezDevice).Store(&fresh); err == nil {
			if resolved, _ := fresh["ServicesResolved"].Value().(bool); resolved {
				conn.servicesResolved.Store(true)
				a.fireOnConnect(conn)
			}
		}
	}()
}

// connectKnownDevices iterates all devices already known to BlueZ and connects
// to any that match the scan filter. This handles the case where a device was
// cached by BlueZ before scanning started and won't emit InterfacesAdded.
func (a *Adapter) connectKnownDevices(ctx context.Context) {
	obj := a.conn.Object(bluezService, "/")
	result := make(map[dbus.ObjectPath]map[string]map[string]dbus.Variant)

	if err := obj.CallWithContext(ctx, methodGetManagedObjects, 0).Store(&result); err != nil {
		return
	}

	for path, interfaces := range result {
		props, ok := interfaces[bluezDevice]
		if !ok {
			continue
		}

		if !strings.HasPrefix(string(path), string(a.adapterPath)) {
			continue
		}

		if !a.deviceMatchesFilter(path, props) {
			continue
		}

		if connected, _ := props["Connected"].Value().(bool); connected {
			a.handleDeviceConnected(ctx, path, props)
			continue
		}

		a.tryConnect(ctx, path)
	}
}

// connectDevice calls org.bluez.Device1.Connect on the given device path.
func (a *Adapter) connectDevice(ctx context.Context, path dbus.ObjectPath) {
	obj := a.conn.Object(bluezService, path)
	if err := obj.CallWithContext(ctx, methodDeviceConnect, 0).Err; err != nil {
		a.logger.Error("failed to connect", "path", path, "error", err)
		return
	}

	// Connect has fully returned, so BlueZ has no operation in flight on this
	// device and pairing won't collide. Drive the connected handling from here
	// — rather than from the Connected signal, which BlueZ emits while Connect
	// is still in flight — to keep connect → pair sequential.
	result := make(map[string]dbus.Variant)
	if err := obj.CallWithContext(ctx, methodGetAll, 0, bluezDevice).Store(&result); err != nil {
		a.logger.Error("reading device properties after connect", "path", path, "error", err)
		return
	}
	a.handleDeviceConnected(ctx, path, result)
}

// fetchDeviceProps returns the current org.bluez.Device1 property snapshot
// for the given path, or an error if BlueZ no longer knows the device or
// the GetAll call fails. Callers decide whether and how to log.
func (a *Adapter) fetchDeviceProps(ctx context.Context, path dbus.ObjectPath) (map[string]dbus.Variant, error) {
	result := make(map[string]dbus.Variant)
	if err := a.conn.Object(bluezService, path).CallWithContext(ctx, methodGetAll, 0, bluezDevice).Store(&result); err != nil {
		return nil, err
	}
	return result, nil
}

// tryConnect attempts to connect to a device if not already connected or
// connecting. The filter check runs against freshly-fetched props so the
// ServiceUUID gate enforces on every path that lands here — including RSSI
// updates from devices we never saw at discovery time.
func (a *Adapter) tryConnect(ctx context.Context, path dbus.ObjectPath) {
	a.connMu.RLock()
	_, connected := a.connections[path]
	a.connMu.RUnlock()
	if connected {
		return
	}

	a.connectingMu.Lock()
	if a.connecting[path] {
		a.connectingMu.Unlock()
		return
	}
	a.connecting[path] = true
	a.connectingMu.Unlock()

	go func() {
		defer func() {
			a.connectingMu.Lock()
			delete(a.connecting, path)
			a.connectingMu.Unlock()
		}()

		props, err := a.fetchDeviceProps(ctx, path)
		if err != nil {
			a.logger.Warn("fetch device props for reconnect", "path", path, "error", err)
			return
		}
		if !a.deviceMatchesFilter(path, props) {
			return
		}

		a.connectDevice(ctx, path)
	}()
}

// pathMatchesMAC returns true if the D-Bus device path ends with the given MAC
// address (with colons replaced by underscores, as BlueZ uses in object paths).
func pathMatchesMAC(path dbus.ObjectPath, mac string) bool {
	normalized := strings.ToUpper(strings.ReplaceAll(mac, ":", "_"))
	return strings.HasSuffix(strings.ToUpper(string(path)), normalized)
}

// deviceMatchesFilter returns true if the device matches all set filter fields.
// The MAC check uses path (always available). The ServiceUUID check looks at
// props["ServiceData"] for a key matching the configured UUID — the Pouch
// peripheral advertises its identifying UUID inside Service Data, not in the
// List of Service UUIDs AD types that BlueZ surfaces via props["UUIDs"].
// Callers must pass non-nil props; use fetchDeviceProps when only the path
// is in hand.
func (a *Adapter) deviceMatchesFilter(path dbus.ObjectPath, props map[string]dbus.Variant) bool {
	if len(a.filter.PeripheralMACs) > 0 {
		matched := false
		for _, mac := range a.filter.PeripheralMACs {
			if pathMatchesMAC(path, mac) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	if a.filter.ServiceUUID != "" {
		serviceData, _ := props["ServiceData"].Value().(map[string]dbus.Variant)
		v, ok := serviceData[string(a.filter.ServiceUUID)]
		if !ok {
			return false
		}
		if a.filter.ServiceDataAccept != nil {
			payload, _ := v.Value().([]byte)
			if !a.filter.ServiceDataAccept(payload) {
				return false
			}
		}
	}

	return true
}

// fireOnConnect calls the OnConnect callback exactly once per connection.
func (a *Adapter) fireOnConnect(conn *Connection) {
	if a.onConnect == nil {
		return
	}
	conn.onConnectOnce.Do(func() {
		a.onConnect(conn)
	})
}

// removeConnection removes a connection from the map and closes its done channel.
// Returns the removed Connection, or nil if no connection existed for that path.
func (a *Adapter) removeConnection(path dbus.ObjectPath) *Connection {
	a.connMu.Lock()
	defer a.connMu.Unlock()
	conn, exists := a.connections[path]
	if !exists {
		return nil
	}
	delete(a.connections, path)
	close(conn.done)
	return conn
}

// handleDeviceDisconnected removes the Connection and calls the OnDisconnect callback.
func (a *Adapter) handleDeviceDisconnected(ctx context.Context, path dbus.ObjectPath, reason error) {
	conn := a.removeConnection(path)
	if conn == nil {
		return
	}

	// If device was previously bonded but services never resolved,
	// the peripheral likely lost its bonding key. Remove the stale
	// bond so a fresh pairing can occur on the next connection.
	if conn.wasBonded && !conn.servicesResolved.Load() {
		a.logger.Info("stale bond detected, removing device", "path", path)
		go func() {
			adapterObj := a.conn.Object(bluezService, a.adapterPath)
			err := adapterObj.CallWithContext(ctx, methodRemoveDevice, 0, path).Err
			if err != nil {
				a.logger.Error("failed to remove device", "path", path, "error", err)
			} else {
				a.logger.Info("removed device from BlueZ", "path", path)
			}
		}()
	}

	if a.onDisconnect != nil {
		a.onDisconnect(conn, reason)
	}
}
