package mongo

import (
	"go.mongodb.org/mongo-driver/v2/bson"

	"dgopher/internal/connection"
	"dgopher/internal/mongosh"
)

// NewCollection opens a collection's documents, found at once.
func NewCollection(h Host, cn *connection.Conn, database, coll string) *CollectionTab {
	return NewCollectionFiltered(h, cn, database, coll, "")
}

// shortID is an _id as the grid and the titles show it.
func shortID(v bson.RawValue) string {
	if v.Type == bson.TypeObjectID {
		h := v.ObjectID().Hex()
		return h[:6] + "…" + h[len(h)-4:]
	}
	return mongosh.FormatValue(v)
}
