// Command server is the habit tracker: one binary with its templates and
// static files embedded (rule 1, web-layout.md).
//
// Environment:
//
//	PORT                  listen port (8080)
//	STORAGE               "fs" (default: DATA_DIR) or "datastore" (GOOGLE_CLOUD_PROJECT)
//	DATA_DIR              filesystem store root (./data)
//	GOOGLE_CLOUD_PROJECT  Datastore project
//	SESSION_SECRET        signs session cookies; unset: nobody can sign in
//	TICK_TOKEN            /tick and /gcal/work credential
//	ADMIN_TOKEN           break-glass: POST /admin/users/{username}/admin
//	WORK_URL              the service's own run.app URL; unset: gcalkit work runs in goroutines
//	VAPID_PRIVATE_KEY     Web Push key (`server -gen-vapid`); unset: no reminders
//	VAPID_SUBJECT         contact for push services: mailto:… or https://… (default: the repo URL)
//	GOOGLE_CLIENT_ID      Google OAuth web client, for Calendar
//	GOOGLE_CLIENT_SECRET
//	GCALKIT_TOKEN_KEY     "kid:base64(32 bytes)", encrypts Google refresh tokens
//	BASE_URL              only if a proxy rewrites Host (gcalkit's redirect/notify URLs)
//	CALENDAR_NAME         the Google calendar created per user ("Habits")
//	SITE_NAME             shown in the header ("Habits")
//	SIGNUPS=closed        turns open sign-up off (ADR 0002)
//	FAKE_GOOGLE=1         local only: an in-process fake Google instead of the real one
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	_ "time/tzdata" // users' zones work whatever the image carries

	"cloud.google.com/go/datastore"
	"github.com/nicocesar/gcalkit"
	"github.com/nicocesar/gcalkit/gcalkittest"

	"github.com/nicocesar/habits/internal/habit"
	"github.com/nicocesar/habits/internal/httpapi"
	"github.com/nicocesar/habits/internal/kv"
	"github.com/nicocesar/habits/internal/webpush"
)

//go:embed templates static
var assets embed.FS

//go:embed version.txt
var versionTxt []byte

// Set at link time (Dockerfile): facts about the build, not the source.
var (
	commit      string
	builtAt     string
	committedAt string
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	genVAPID := flag.Bool("gen-vapid", false, "print a new VAPID key pair and exit")
	flag.Parse()
	if *genVAPID {
		priv, k, err := webpush.GenerateKeys()
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("VAPID_PRIVATE_KEY=%s\n# public key (sent to browsers, derived from the private one): %s\n", priv, k.Public)
		return
	}

	ctx := context.Background()
	var backend kv.Backend
	switch env("STORAGE", "fs") {
	case "datastore":
		c, err := datastore.NewClient(ctx, env("GOOGLE_CLOUD_PROJECT", os.Getenv("PROJECT_ID")))
		if err != nil {
			log.Fatalf("datastore: %v", err)
		}
		backend = kv.NewDatastore(c, "")
	default:
		fs, err := kv.NewFS(env("DATA_DIR", "./data"))
		if err != nil {
			log.Fatalf("fs store: %v", err)
		}
		backend = fs
	}

	svc := &habit.Service{Store: habit.NewStore(backend), CalendarName: env("CALENDAR_NAME", "Habits")}

	var vapidPublic string
	if key := os.Getenv("VAPID_PRIVATE_KEY"); key != "" {
		k, err := webpush.ParseKeys(key)
		if err != nil {
			log.Fatalf("VAPID_PRIVATE_KEY: %v", err)
		}
		svc.Push = &webpush.Sender{Keys: k, Subject: env("VAPID_SUBJECT", "https://github.com/nicocesar/habits")}
		vapidPublic = k.Public
	} else {
		log.Printf("VAPID_PRIVATE_KEY unset: reminders are off")
	}

	tickToken := os.Getenv("TICK_TOKEN")
	// gcalkit asks who is signed in; the server, built after it, knows.
	var srv *httpapi.Server
	currentUser := func(r *http.Request) (string, bool) { return srv.CurrentUserID(r) }
	cal, closeFake, err := newCal(svc, backend, tickToken, currentUser)
	if err != nil {
		log.Fatalf("gcalkit: %v", err)
	}
	defer closeFake()
	svc.Cal = cal

	srv, err = httpapi.New(httpapi.Config{
		Service: svc, Cal: cal, Assets: assets,
		SessionSecret: os.Getenv("SESSION_SECRET"),
		TickToken:     tickToken,
		AdminToken:    os.Getenv("ADMIN_TOKEN"),
		VAPIDPublic:   vapidPublic,
		SignupsClosed: os.Getenv("SIGNUPS") == "closed",
		SiteName:      env("SITE_NAME", "Habits"),
		Version:       strings.TrimSpace(string(versionTxt)),
		Commit:        commit,
		CommittedAt:   committedAt,
	})
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	if os.Getenv("SESSION_SECRET") == "" {
		log.Printf("SESSION_SECRET unset: nobody can sign in")
	}

	addr := ":" + env("PORT", "8080")
	log.Printf("habits %s (%s, built %s) listening on %s", strings.TrimSpace(string(versionTxt)), env("COMMIT", commit), builtAt, addr)
	log.Fatal(http.ListenAndServe(addr, srv))
}

// newCal builds the gcalkit client, or nil when Google isn't configured.
// The kv backend holds gcalkit's records too (ADR 0001).
func newCal(svc *habit.Service, backend kv.Backend, tickToken string, currentUser func(*http.Request) (string, bool)) (*gcalkit.Client, func(), error) {
	noop := func() {}
	cfg := gcalkit.Config{
		ClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		ClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		TokenKey:     os.Getenv("GCALKIT_TOKEN_KEY"),
		TickToken:    tickToken,
		WorkURL:      os.Getenv("WORK_URL"),
		BaseURL:      os.Getenv("BASE_URL"),
		Source:       svc,
		CurrentUser:  currentUser,
		// Calendars keep extending for as long as reminders keep going
		// (ADR 0005): Live means used within 30 days.
		LiveWindow: habit.IdleWindow,
		OnBroken: func(c gcalkit.Connection) {
			log.Printf("gcal: connection %s of user %s is broken", c.ID, c.UserID)
		},
	}
	if os.Getenv("FAKE_GOOGLE") == "1" {
		g := gcalkittest.NewFakeGoogle()
		g.AutoNotify = true
		g.AddAccount("you@example.com", "America/New_York")
		cfg.ClientID, cfg.ClientSecret = gcalkittest.FakeClientID, gcalkittest.FakeClientSecret
		cfg.Endpoints = g.Endpoints()
		if cfg.TokenKey == "" {
			cfg.TokenKey = "dev:" + strings.Repeat("A", 43) + "="
		}
		log.Printf("FAKE_GOOGLE=1: calendar sync talks to an in-process fake Google (%s)", g.URL())
		noop = g.Close
	} else if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.TokenKey == "" {
		log.Printf("Google Calendar is off: set GOOGLE_CLIENT_ID, GOOGLE_CLIENT_SECRET and GCALKIT_TOKEN_KEY")
		return nil, noop, nil
	}
	cfg.Store = kv.GCalStore(backend)
	c, err := gcalkit.New(cfg)
	return c, noop, err
}
