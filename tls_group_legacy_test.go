//go:build !go1.26

package main

// A verified connection on the legacy agent carries no negotiated group.
const verifiedUpdateGroup = ""
