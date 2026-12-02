package kv_test

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/datastore"
	"github.com/nicocesar/gcalkit"
	"github.com/nicocesar/gcalkit/gcalkittest"

	"github.com/nicocesar/habits/internal/kv"
)

func TestFSStore(t *testing.T) {
	gcalkittest.TestStore(t, func(t *testing.T) gcalkit.Store {
		b, err := kv.NewFS(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return kv.GCalStore(b)
	})
}

// Runs against the Datastore emulator:
//
//	gcloud beta emulators datastore start --no-store-on-disk --consistency=1.0 &
//	$(gcloud beta emulators datastore env-init)
func TestDatastoreStore(t *testing.T) {
	if os.Getenv("DATASTORE_EMULATOR_HOST") == "" {
		t.Skip("start the Datastore emulator to run this test")
	}
	c, err := datastore.NewClient(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	var n atomic.Int64
	gcalkittest.TestStore(t, func(t *testing.T) gcalkit.Store {
		return kv.GCalStore(kv.NewDatastore(c, fmt.Sprintf("t%d-%d", time.Now().UnixNano(), n.Add(1))))
	})
}
