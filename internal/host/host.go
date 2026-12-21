// Package host exposes a common API over the win, macos and linux backends.
// Build constraints select the implementation. Linux and macOS share Unix
// file locking and manager root identity checks here.
package host
