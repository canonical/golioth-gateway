package bluez

import (
	"bufio"
	"fmt"
	"log/slog"
	"os"
	"strings"
)

// SecurityLevel defines the required BLE security level for connections.
type SecurityLevel int

const (
	SecurityLevel1 SecurityLevel = 1
	SecurityLevel2 SecurityLevel = 2
	// SecurityLevel3 requires encrypted and authenticated connections.
	// Pairing uses numeric comparison. Auto-confirmation provides encryption
	// but no MITM protection unless the passkey handler performs real verification.
	SecurityLevel3 SecurityLevel = 3

	// SecurityLevel4 requires LE Secure Connections (LESC) and authenticated
	// pairing. Provides the strongest BLE security guarantee.
	SecurityLevel4 SecurityLevel = 4
)

// AutoConfirmPasskey returns a PasskeyHandler that confirms all passkeys automatically.
// It provides encryption but no MITM protection. Suitable for controlled
// deployments where physical proximity is controlled.
func AutoConfirmPasskey(logger *slog.Logger) func(*Device, uint32) bool {
	return func(_ *Device, passkey uint32) bool {
		logger.Info(fmt.Sprintf("Auto-confirming passkey: %06d", passkey))
		return true
	}
}

// ManualConfirmPasskey returns a PasskeyHandler that prompts the user on stdin
// to confirm or reject a passkey during pairing.
//
// It requires an interactive terminal: it blocks on stdin and rejects the
// passkey if stdin is closed or returns EOF. A daemon with no stdin attached
// (e.g. a snap service) cannot use this handler; use AutoConfirmPasskey there.
func ManualConfirmPasskey(logger *slog.Logger) func(*Device, uint32) bool {
	return func(device *Device, passkey uint32) bool {
		logger.Info(fmt.Sprintf("Passkey for %s: %06d", device.Address(), passkey))
		fmt.Print("Confirm? [y/N]: ")

		scanner := bufio.NewScanner(os.Stdin)
		if !scanner.Scan() {
			return false
		}

		return strings.TrimSpace(strings.ToLower(scanner.Text())) == "y"
	}
}
