package secrets

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// ProviderOwner names the program that owns the Secret Service on the
// session bus (for example "gnome-keyring-d" or "keepassxc"), for the log: when
// accounts are signed out after a restart, it shows whether another secret
// manager answered than before. "none" means nothing owns the name right now.
// It is only a diagnostic and never fails; inside a sandbox the process name
// may be out of reach and the bus name is returned instead.
func ProviderOwner() string {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return "unknown (" + err.Error() + ")"
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	bus := conn.BusObject()
	var owner string
	if err := bus.CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, "org.freedesktop.secrets").Store(&owner); err != nil {
		if strings.Contains(err.Error(), "NameHasNoOwner") {
			return "none"
		}
		return "unknown (" + err.Error() + ")"
	}
	var pid uint32
	if err := bus.CallWithContext(ctx, "org.freedesktop.DBus.GetConnectionUnixProcessID", 0, owner).Store(&pid); err == nil {
		if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return "unknown (" + owner + ")"
}
