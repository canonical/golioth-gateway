package bluez

// ScanFilter restricts which peripherals the adapter connects to.
// Only peripherals matching all set fields are considered.
type ScanFilter struct {
	// ServiceUUID filters peripherals by a UUID present as a key in the
	// device's advertised Service Data (AD type 0x16/0x20/0x21). Only
	// peripherals whose advertising payload includes Service Data tagged
	// with this UUID will be connected to.
	//
	// This does NOT match against the "List of Service UUIDs" AD types —
	// BlueZ exposes those via props["UUIDs"] and supports them in
	// SetDiscoveryFilter, but the Pouch peripheral advertises its
	// identifying UUID only inside Service Data.
	ServiceUUID UUID

	// ServiceDataAccept is an optional predicate that runs after
	// ServiceUUID matches. The argument is the Service Data payload —
	// i.e. the bytes that follow the UUID prefix in the AD field. If
	// nil, any payload (including empty) is accepted. Use this to gate
	// on protocol-specific fields encoded in Service Data, like
	// version bytes or sync-request flags.
	ServiceDataAccept func(payload []byte) bool

	// PeripheralMACs filters peripherals by their MAC address.
	// Only peripherals whose MAC address matches one of the entries will be connected to.
	// An empty slice allows any MAC address.
	PeripheralMACs []string

	// ReconnectTriggers names the Device1 properties whose PropertiesChanged
	// signal should cause a reconnect attempt for an already-known device.
	// Each trigger re-evaluates the filter against fresh props and connects
	// if the device still matches. Empty means no automatic reconnect on
	// property changes — the adapter still connects once when a matching
	// device first appears via InterfacesAdded.
	//
	// Typical values:
	//   ["RSSI"]                 — retry on every advert seen
	//   ["RSSI", "ServiceData"]  — also re-evaluate when AD payload bytes change
	ReconnectTriggers []string
}
