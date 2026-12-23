package module

import (
	"log"
	"regexp"
	"runtime/debug"
)

// Go runs fn on a new goroutine owned by moduleID. A panic in fn is recovered and logged instead of
// taking the whole host process down: every module background worker should start through it.
func Go(moduleID, name string, fn func()) {
	go func() {
		defer Recover(moduleID, name)
		fn()
	}()
}

// Recover logs a recovered panic for moduleID/name. Use it as `defer module.Recover(id, name)` in
// goroutines that cannot be started through Go.
func Recover(moduleID, name string) {
	if r := recover(); r != nil {
		log.Printf("[%s] %s panic recovered: %v\n%s", moduleID, name, r, debug.Stack())
	}
}

// EventTypePattern is the shape of an event type: "<scope>.<name>" with lowercase segments.
var EventTypePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*(\.[a-z0-9_-]+)+$`)

// ValidEventType reports whether typ matches EventTypePattern.
func ValidEventType(typ string) bool { return EventTypePattern.MatchString(typ) }
