package ble

// Bits within the flags byte of the Pouch advertising Service Data payload.
const advFlagSyncRequest = 0x01

// pouchSyncRequested returns true if the Service Data payload's flags byte
// has the SYNC_REQUEST bit set — i.e. the peripheral is explicitly asking
// the gateway to connect and run a sync session. Used as the
// ScanFilter.ServiceDataAccept predicate so the gateway only connects on
// peripheral intent, not on every Pouch advert.
func pouchSyncRequested(payload []byte) bool {
	if len(payload) < 2 {
		return false
	}
	return payload[1]&advFlagSyncRequest != 0
}
