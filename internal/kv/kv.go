// Package kv is the one storage contract this app has: versioned records in
// named tables, read by key or by an equality filter on one indexed property
// (rule 4: no composite indexes). It is gcalkit's Table contract, reused for
// the app's own records so one implementation per backend serves both
// (ADR 0001).
//
// Two backends: Datastore (production) and FS (development, a JSON file per
// table under a directory). Both are checked by gcalkittest.TestStore.
package kv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nicocesar/gcalkit"
)

// The contract's types, re-exported so app code reads as kv.*.
type (
	Record = gcalkit.Record
	Query  = gcalkit.Query
)

// Entry is a stored record with its key and version.
type Entry[T Record] = gcalkit.Entry[T]

// Table is one record type's storage.
type Table[T Record] = gcalkit.Table[T]

var (
	ErrNotFound = gcalkit.ErrNotFound
	ErrConflict = gcalkit.ErrConflict
)

// Backend stores raw rows; NewTable adds the typing.
type Backend interface {
	raw(kind string) rawTable
}

type row struct {
	Version int64             `json:"v"`
	Data    json.RawMessage   `json:"data"`
	Index   map[string]string `json:"index,omitempty"`
}

type rawTable interface {
	get(ctx context.Context, key string) (row, error)
	// put follows Entry's version rules and returns the new version.
	put(ctx context.Context, key string, version int64, r row) (int64, error)
	del(ctx context.Context, key string, version int64) error
	// list filters on field == value; an empty field lists everything.
	list(ctx context.Context, field, value string) (map[string]row, error)
}

// NewTable returns the typed table kind on b.
func NewTable[T Record](b Backend, kind string) Table[T] {
	return &table[T]{raw: b.raw(kind)}
}

type table[T Record] struct{ raw rawTable }

func (t *table[T]) Get(ctx context.Context, key string) (Entry[T], error) {
	r, err := t.raw.get(ctx, key)
	if err != nil {
		return Entry[T]{}, err
	}
	return decode[T](key, r)
}

func (t *table[T]) Put(ctx context.Context, e Entry[T]) (Entry[T], error) {
	data, err := json.Marshal(e.Value)
	if err != nil {
		return Entry[T]{}, err
	}
	v, err := t.raw.put(ctx, e.Key, e.Version, row{Data: data, Index: e.Value.Index()})
	if err != nil {
		return Entry[T]{}, err
	}
	e.Version = v
	return e, nil
}

func (t *table[T]) Delete(ctx context.Context, key string, version int64) error {
	return t.raw.del(ctx, key, version)
}

func (t *table[T]) List(ctx context.Context, q Query) ([]Entry[T], error) {
	if q.Field != "" {
		var zero T
		if _, ok := zero.Index()[q.Field]; !ok {
			return nil, fmt.Errorf("kv: %T has no index %q", zero, q.Field)
		}
	}
	rows, err := t.raw.list(ctx, q.Field, q.Value)
	if err != nil {
		return nil, err
	}
	out := make([]Entry[T], 0, len(rows))
	for k, r := range rows {
		e, err := decode[T](k, r)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func decode[T Record](key string, r row) (Entry[T], error) {
	e := Entry[T]{Key: key, Version: r.Version}
	if err := json.Unmarshal(r.Data, &e.Value); err != nil {
		return Entry[T]{}, fmt.Errorf("kv: decode %q: %w", key, err)
	}
	return e, nil
}

// checkVersion applies Entry's rules for a put of version onto a stored
// version cur (0: absent).
func checkVersion(cur, version int64) error {
	switch {
	case version == 0 && cur != 0:
		return ErrConflict
	case version != 0 && cur == 0:
		return ErrNotFound
	case version != 0 && cur != version:
		return ErrConflict
	}
	return nil
}

// Update reads key, lets change edit it (exists reports whether it was
// there) and writes it back, retrying on a concurrent writer. change may
// return ErrSkip to write nothing.
func Update[T Record](ctx context.Context, t Table[T], key string, change func(e *Entry[T], exists bool) error) (Entry[T], error) {
	for range 8 {
		e, err := t.Get(ctx, key)
		exists := err == nil
		if err != nil && !errors.Is(err, ErrNotFound) {
			return Entry[T]{}, err
		}
		if !exists {
			e = Entry[T]{Key: key}
		}
		if err := change(&e, exists); err != nil {
			if errors.Is(err, ErrSkip) {
				return e, nil
			}
			return Entry[T]{}, err
		}
		out, err := t.Put(ctx, e)
		if errors.Is(err, ErrConflict) || (errors.Is(err, ErrNotFound) && exists) {
			continue
		}
		return out, err
	}
	return Entry[T]{}, ErrConflict
}

// ErrSkip, returned by an Update's change, leaves the record as it is.
var ErrSkip = errors.New("kv: skip")

// GCalStore is gcalkit's Store on b, in tables named "GCal<Table>".
func GCalStore(b Backend) gcalkit.Store {
	return gcalkit.Store{
		Connections: NewTable[gcalkit.ConnectionRecord](b, "GCalConnections"),
		Bindings:    NewTable[gcalkit.BindingRecord](b, "GCalBindings"),
		Calendars:   NewTable[gcalkit.CalendarRecord](b, "GCalCalendars"),
		Blocks:      NewTable[gcalkit.BlockSetRecord](b, "GCalBlocks"),
		Events:      NewTable[gcalkit.EventRecord](b, "GCalEvents"),
		Channels:    NewTable[gcalkit.ChannelRecord](b, "GCalChannels"),
		Jobs:        NewTable[gcalkit.JobRecord](b, "GCalJobs"),
		Trace:       NewTable[gcalkit.TraceRecord](b, "GCalTrace"),
		Meters:      NewTable[gcalkit.MeterRecord](b, "GCalMeters"),
	}
}
