package utils

import "strings"

// ServerURL returns a configured server URL ending in exactly one slash, so a path can be
// appended to it whether or not the user typed the trailing slash. Without this,
// "https://host.example.com" and "rest/api/" concatenate into the bogus host
// "host.example.comrest".
func ServerURL(configured string) string {
	return strings.TrimRight(configured, "/") + "/"
}
