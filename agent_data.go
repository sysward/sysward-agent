package main

import "encoding/json"

type AgentData struct {
	Crypto             *CryptoInventory   `json:"crypto_inventory,omitempty"`
	Packages           []OsPackage        `json:"packages"`
	SystemUpdates      Updates            `json:"system_updates"`
	PackageScanFailed  bool               `json:"package_scan_failed,omitempty"`
	AppleScanFailed    bool               `json:"apple_update_scan_failed,omitempty"`
	HomebrewScanFailed bool               `json:"homebrew_scan_failed,omitempty"`
	MacOSUpdateMode    string             `json:"macos_update_mode,omitempty"`
	OperatingSystem    OperatingSystem    `json:"operating_system"`
	Sources            []Source           `json:"sources"`
	InstalledPackages  []string           `json:"installed_packages"`
	InstalledInventory []InstalledPackage `json:"installed_inventory,omitempty"`
	Group              string             `json:"group"`
	CustomHostname     string             `json:"custom_hostname"`
	Hostname           string             `json:"hostname"`
	RebootRequired     bool               `json:"reboot_required"`
	// Capabilities are the newer job types this agent runs ("reboot"). A
	// server that does not know the field ignores it.
	Capabilities []string `json:"capabilities,omitempty"`
}

func (a AgentData) ToJson() (string, error) {
	o, err := json.Marshal(a)
	return string(o), err
}
