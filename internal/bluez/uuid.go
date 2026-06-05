package bluez

// UUID represents a BLE UUID. BLE UUIDs are either 16-bit (assigned by the
// Bluetooth SIG) or 128-bit (vendor-defined). Both are stored as a string
// in canonical UUID format: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx.
type UUID string
