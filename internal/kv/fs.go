package kv

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
)

// FS is the development backend: each table is one JSON file in Dir,
// rewritten on every change. One process only; the mutex is the
// compare-and-swap.
type FS struct {
	dir    string
	mu     sync.Mutex
	tables map[string]*fsTable
}

// NewFS opens (creating) dir.
func NewFS(dir string) (*FS, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &FS{dir: dir, tables: map[string]*fsTable{}}, nil
}

func (f *FS) raw(kind string) rawTable {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.tables[kind]; ok {
		return t
	}
	t := &fsTable{path: filepath.Join(f.dir, kind+".json")}
	f.tables[kind] = t
	return t
}

type fsTable struct {
	path   string
	mu     sync.Mutex
	rows   map[string]row
	loaded bool
}

func (t *fsTable) load() error {
	if t.loaded {
		return nil
	}
	t.rows = map[string]row{}
	b, err := os.ReadFile(t.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &t.rows); err != nil {
			return err
		}
	}
	t.loaded = true
	return nil
}

func (t *fsTable) save() error {
	b, err := json.MarshalIndent(t.rows, "", " ")
	if err != nil {
		return err
	}
	tmp := t.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, t.path)
}

func (t *fsTable) get(_ context.Context, key string) (row, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.load(); err != nil {
		return row{}, err
	}
	r, ok := t.rows[key]
	if !ok {
		return row{}, ErrNotFound
	}
	return r, nil
}

func (t *fsTable) put(_ context.Context, key string, version int64, r row) (int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.load(); err != nil {
		return 0, err
	}
	cur := t.rows[key].Version
	if err := checkVersion(cur, version); err != nil {
		return 0, err
	}
	r.Version = cur + 1
	prev, had := t.rows[key]
	t.rows[key] = r
	if err := t.save(); err != nil {
		if had {
			t.rows[key] = prev
		} else {
			delete(t.rows, key)
		}
		return 0, err
	}
	return r.Version, nil
}

func (t *fsTable) del(_ context.Context, key string, version int64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.load(); err != nil {
		return err
	}
	r, ok := t.rows[key]
	switch {
	case !ok && version == 0:
		return nil
	case !ok:
		return ErrNotFound
	case version != 0 && r.Version != version:
		return ErrConflict
	}
	delete(t.rows, key)
	if err := t.save(); err != nil {
		t.rows[key] = r
		return err
	}
	return nil
}

func (t *fsTable) list(_ context.Context, field, value string) (map[string]row, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.load(); err != nil {
		return nil, err
	}
	if field == "" {
		return maps.Clone(t.rows), nil
	}
	out := map[string]row{}
	for k, r := range t.rows {
		if r.Index[field] == value {
			out[k] = r
		}
	}
	return out, nil
}
