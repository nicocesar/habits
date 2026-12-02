package kv

import (
	"context"
	"errors"

	"cloud.google.com/go/datastore"
)

// Datastore is the production backend (Firestore in Datastore mode). Each
// record is one entity of the table's kind: "v" (version), "data" (the
// record as JSON, not indexed) and one indexed "i_<Field>" per Index entry.
type Datastore struct {
	c  *datastore.Client
	ns string
}

// NewDatastore uses c in namespace ns ("" for the default).
func NewDatastore(c *datastore.Client, ns string) *Datastore { return &Datastore{c: c, ns: ns} }

func (d *Datastore) raw(kind string) rawTable { return &dsTable{d: d, kind: kind} }

type dsTable struct {
	d    *Datastore
	kind string
}

func (t *dsTable) key(name string) *datastore.Key {
	k := datastore.NameKey(t.kind, name, nil)
	k.Namespace = t.d.ns
	return k
}

func (t *dsTable) get(ctx context.Context, key string) (row, error) {
	var props datastore.PropertyList
	if err := t.d.c.Get(ctx, t.key(key), &props); err != nil {
		if errors.Is(err, datastore.ErrNoSuchEntity) {
			return row{}, ErrNotFound
		}
		return row{}, err
	}
	return fromProps(props), nil
}

func (t *dsTable) put(ctx context.Context, key string, version int64, r row) (int64, error) {
	var next int64
	_, err := t.d.c.RunInTransaction(ctx, func(tx *datastore.Transaction) error {
		cur, err := txVersion(tx, t.key(key))
		if err != nil {
			return err
		}
		if err := checkVersion(cur, version); err != nil {
			return err
		}
		next = cur + 1
		r.Version = next
		_, err = tx.Put(t.key(key), toProps(r))
		return err
	})
	if err != nil {
		return 0, txErr(err)
	}
	return next, nil
}

func (t *dsTable) del(ctx context.Context, key string, version int64) error {
	if version == 0 {
		return t.d.c.Delete(ctx, t.key(key))
	}
	_, err := t.d.c.RunInTransaction(ctx, func(tx *datastore.Transaction) error {
		cur, err := txVersion(tx, t.key(key))
		if err != nil {
			return err
		}
		switch {
		case cur == 0:
			return ErrNotFound
		case cur != version:
			return ErrConflict
		}
		return tx.Delete(t.key(key))
	})
	return txErr(err)
}

func (t *dsTable) list(ctx context.Context, field, value string) (map[string]row, error) {
	q := datastore.NewQuery(t.kind).Namespace(t.d.ns)
	if field != "" {
		q = q.FilterField("i_"+field, "=", value)
	}
	var rows []datastore.PropertyList
	keys, err := t.d.c.GetAll(ctx, q, &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[string]row, len(rows))
	for i, p := range rows {
		out[keys[i].Name] = fromProps(p)
	}
	return out, nil
}

func txVersion(tx *datastore.Transaction, k *datastore.Key) (int64, error) {
	var props datastore.PropertyList
	if err := tx.Get(k, &props); err != nil {
		if errors.Is(err, datastore.ErrNoSuchEntity) {
			return 0, nil
		}
		return 0, err
	}
	r := fromProps(props)
	if r.Version == 0 {
		return 0, errors.New("kv: entity without version")
	}
	return r.Version, nil
}

func txErr(err error) error {
	if errors.Is(err, datastore.ErrConcurrentTransaction) {
		return ErrConflict
	}
	return err
}

func toProps(r row) *datastore.PropertyList {
	props := datastore.PropertyList{
		{Name: "v", Value: r.Version, NoIndex: true},
		{Name: "data", Value: []byte(r.Data), NoIndex: true},
	}
	for f, v := range r.Index {
		props = append(props, datastore.Property{Name: "i_" + f, Value: v})
	}
	return &props
}

func fromProps(props datastore.PropertyList) row {
	r := row{Index: map[string]string{}}
	for _, p := range props {
		switch {
		case p.Name == "v":
			r.Version, _ = p.Value.(int64)
		case p.Name == "data":
			b, _ := p.Value.([]byte)
			r.Data = b
		case len(p.Name) > 2 && p.Name[:2] == "i_":
			s, _ := p.Value.(string)
			r.Index[p.Name[2:]] = s
		}
	}
	return r
}
