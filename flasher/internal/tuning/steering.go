// Package tuning shares MF289F setup between first boot and post-install.
package tuning

import _ "embed"

// InstallPacketSteering installs OpenWrt's platform hook after the tuner
// is in place. The caller decides how to handle an existing custom hook.
//
//go:embed install-packet-steering.sh
var InstallPacketSteering string
