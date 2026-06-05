package bluez

// Address represents a BLE device address in the format XX:XX:XX:XX:XX:XX.
type Address string

// String returns the address as a human-readable string.
func (a Address) String() string {
	return string(a)
}
