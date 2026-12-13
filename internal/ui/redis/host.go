package redis

import "dgopher/internal/ui/host"

// Host is what the Redis view needs of the app.
type Host interface {
	host.Base
	// AskDiscard asks whether to drop what reason says, on a button named
	// action, then calls onDiscard.
	AskDiscard(title, reason, action string, onDiscard func())
}
