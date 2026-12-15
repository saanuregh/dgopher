package redis

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"strconv"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/host"
)

// open shows a key.
func (r *Tab) open(key string) {
	r.selected = key
	r.stream, r.vector, r.series = streamState{}, vectorState{}, seriesState{}
	r.loadKey()
}

func (r *Tab) loadKey() {
	key := r.selected
	if key == "" {
		return
	}
	r.loadingKey, r.keyErr = true, ""
	r.valueGen++
	gen := r.valueGen
	kv, cfg := r.conn.KV(), r.conn.Config
	r.loadLatest(func() bool { return gen == r.valueGen }, &r.loadingKey, &r.keyErr, 30*time.Second, func(ctx context.Context) (func(), error) {
		start := time.Now()
		info, err := kv.Info(ctx, key)
		var value string
		var fields []db.Field
		var pos db.ItemsPos
		done := true
		switch {
		case err != nil || info.Type == "none":
		case info.Type == "string":
			value, err = kv.ReadString(ctx, key, stringStart)
		case info.Type == "ReJSON-RL":
			value, err = readJSON(ctx, kv, key)
		case slices.Contains(itemTypes, info.Type):
			fields, pos, done, err = readPage(ctx, kv, key, info.Type, db.ItemsPos{})
		}
		rows := int64(-1)
		if slices.Contains(itemTypes, info.Type) {
			rows = int64(len(fields))
		}
		// Several commands read a value, as its type asks: the entry
		// says what was read rather than one of them.
		r.recordRead(cfg, "read the value of "+cmp.Or(info.Type, "the")+" key "+key, rows, start, err)
		return func() {
			// Whole when read in full (RedisJSON) or shorter than asked:
			// the length read before may be of another moment.
			r.info = info
			r.setStringValue(value, info.Type == "ReJSON-RL" || len(value) < stringStart)
			r.strView = newDecodeView(value)
			// An element's vector and attributes, and a series' samples,
			// are read again too.
			r.vector, r.series.readFor = vectorState{}, ""
			r.fields, r.itemsPos, r.itemsDone = nil, pos, done
			r.addItems(fields)
			r.ttlIn, r.ttlErr = "", ""
			if info.TTL > 0 {
				r.ttlIn = strconv.Itoa(int((info.TTL + time.Second - 1) / time.Second))
			}
		}, err
	})
}

// readPage reads a page of a key's items, a hash's fields with their
// times to live where the server keeps them.
func readPage(ctx context.Context, kv *db.KV, key, typ string, pos db.ItemsPos) ([]db.Field, db.ItemsPos, bool, error) {
	fields, next, done, err := kv.ReadItems(ctx, key, typ, pos, itemsPage)
	if err != nil || typ != "hash" || !kv.FieldExpiry() {
		return fields, next, done, err
	}
	names := lists.Map(fields, func(f db.Field) string { return f.Name })
	// Without the times to live, as a user denied HPTTL reads it, the
	// fields still show.
	ttls, _ := kv.FieldTTLs(ctx, key, names)
	for i := range ttls {
		fields[i].TTL = ttls[i]
	}
	return fields, next, done, nil
}

// addItems adds read items to those shown, but for those a scan gave
// again; a hash's in the order of their names, a set's of their values.
func (r *Tab) addItems(fields []db.Field) {
	seen := make(map[string]bool, len(r.fields))
	for _, f := range r.fields {
		seen[f.Name+"\x00"+f.Value] = true
	}
	for _, f := range fields {
		if id := f.Name + "\x00" + f.Value; !seen[id] {
			seen[id] = true
			r.fields = append(r.fields, f)
		}
	}
	// The chosen item stays chosen where the sort moves it: actions on
	// it go by its row.
	var chosen *db.Field
	if r.fieldRow >= 0 && r.fieldRow < len(r.fields) {
		f := r.fields[r.fieldRow]
		chosen = &f
	}
	switch r.info.Type {
	case "hash":
		sort.SliceStable(r.fields, func(i, j int) bool { return r.fields[i].Name < r.fields[j].Name })
	case "set":
		sort.SliceStable(r.fields, func(i, j int) bool { return r.fields[i].Value < r.fields[j].Value })
	}
	if chosen != nil {
		r.fieldRow = slices.IndexFunc(r.fields, func(f db.Field) bool { return f.Name == chosen.Name && f.Value == chosen.Value })
	}
}

// recordRead audits a multi-command read described in plain text.
func (r *Tab) recordRead(cfg db.Config, detail string, rows int64, start time.Time, err error) {
	r.a.Record(&cfg, audit.Event{Kind: audit.KindCommand, Database: cfg.Database, Detail: detail,
		Rows: rows, DurationMS: time.Since(start).Milliseconds(), Err: err})
}

// loadMore reads the next page of the key's items.
func (r *Tab) loadMore() {
	if r.loadingKey || r.itemsDone {
		return
	}
	r.loadingKey = true
	gen := r.valueGen
	kv, cfg, key, typ, pos := r.conn.KV(), r.conn.Config, r.selected, r.info.Type, r.itemsPos
	r.loadLatest(func() bool { return gen == r.valueGen }, &r.loadingKey, &r.keyErr, 30*time.Second, func(ctx context.Context) (func(), error) {
		start := time.Now()
		fields, next, done, err := readPage(ctx, kv, key, typ, pos)
		r.recordRead(cfg, "read more items of "+cmp.Or(typ, "the")+" key "+key, int64(len(fields)), start, err)
		return func() {
			r.itemsPos, r.itemsDone = next, done
			r.addItems(fields)
		}, err
	})
}

// loadWhole reads all of a string shown in part.
func (r *Tab) loadWhole() {
	kv, cfg, key := r.conn.KV(), r.conn.Config, r.selected
	if kv == nil {
		r.keyErr = cfg.Name + " is not connected."
		return
	}
	if key == "" {
		return
	}
	r.loadingKey, r.keyErr = true, ""
	gen := r.valueGen
	r.loadLatest(func() bool { return gen == r.valueGen }, &r.loadingKey, &r.keyErr, 60*time.Second, func(ctx context.Context) (func(), error) {
		start := time.Now()
		value, err := kv.ReadString(ctx, key, 0)
		r.recordRead(cfg, "read the whole value of string key "+key, -1, start, err)
		return func() { r.setStringValue(value, true) }, err
	})
}

// loadLatest runs read in the background within timeout; while current, its
// result clears loading, then sets errText or applies.
func (r *Tab) loadLatest(current func() bool, loading *bool, errText *string, timeout time.Duration, read func(context.Context) (apply func(), err error)) {
	host.BackgroundResetOnPanic(r.a, func() {
		if current() {
			*loading = false
		}
	}, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		apply, err := read(ctx)
		return func() {
			if !current() {
				return
			}
			*loading = false
			if err != nil {
				*errText = err.Error()
				return
			}
			apply()
		}
	})
}
