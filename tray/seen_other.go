//go:build !darwin

package main

// frontTabs would return the sessions whose terminal tab is in front; only
// macOS lets the tray ask a terminal which tab that is.
func frontTabs([]termSession) []string { return nil }
