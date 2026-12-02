// Package webpush sends Web Push messages: payload encryption per RFC 8291
// (aes128gcm, RFC 8188) and VAPID authentication per RFC 8292, written on
// the standard library (rule 1: a small hand-written client, no SDK;
// ADR 0004).
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var b64 = base64.RawURLEncoding

// Subscription is what the browser's PushManager.subscribe returns.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// Keys are the application server's VAPID key pair.
type Keys struct {
	priv *ecdsa.PrivateKey
	// Public is the uncompressed P-256 point, base64url: the
	// applicationServerKey the browser subscribes with.
	Public string
}

// ParseKeys reads a base64url (or std base64) raw 32-byte P-256 scalar,
// the VAPID_PRIVATE_KEY format GenerateKeys prints.
func ParseKeys(private string) (*Keys, error) {
	raw, err := decodeB64(private)
	if err != nil {
		return nil, fmt.Errorf("webpush: private key: %w", err)
	}
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, fmt.Errorf("webpush: private key: %w", err)
	}
	pub, err := priv.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &Keys{priv: priv, Public: b64.EncodeToString(pub)}, nil
}

// GenerateKeys makes a new VAPID key pair; it returns the private key in
// ParseKeys's format.
func GenerateKeys() (private string, k *Keys, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", nil, err
	}
	raw, err := priv.Bytes()
	if err != nil {
		return "", nil, err
	}
	private = b64.EncodeToString(raw)
	k, err = ParseKeys(private)
	return private, k, err
}

func decodeB64(s string) ([]byte, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "=")
	if b, err := b64.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// Message is one push.
type Message struct {
	Payload []byte        // shown to the service worker; ≤ ~3 KB
	TTL     time.Duration // how long the push service keeps it for an offline device
	Topic   string        // optional: a newer message with the same topic replaces an undelivered one
	Urgency string        // "very-low" | "low" | "normal" | "high"; empty: normal
}

// ErrGone means the subscription no longer exists (404/410): forget it.
var ErrGone = errors.New("webpush: subscription gone")

// Sender sends pushes with one VAPID identity.
type Sender struct {
	Keys    *Keys
	Subject string // "mailto:…" or an https URL, per RFC 8292
	HTTP    *http.Client
	Now     func() time.Time
}

// Send encrypts m for sub and posts it to the push service.
func (s *Sender) Send(ctx context.Context, sub Subscription, m Message) error {
	body, err := Encrypt(sub, m.Payload)
	if err != nil {
		return err
	}
	u, err := url.Parse(sub.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("webpush: bad endpoint %q", sub.Endpoint)
	}
	jwt, err := s.vapidJWT(u.Scheme + "://" + u.Host)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	ttl := m.TTL
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", strconv.Itoa(int(ttl.Seconds())))
	if m.Urgency != "" {
		req.Header.Set("Urgency", m.Urgency)
	}
	if m.Topic != "" {
		req.Header.Set("Topic", m.Topic)
	}
	req.Header.Set("Authorization", "vapid t="+jwt+", k="+s.Keys.Public)
	hc := s.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrGone
	case resp.StatusCode >= 300:
		return fmt.Errorf("webpush: %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// vapidJWT signs the RFC 8292 token for the push service at aud.
func (s *Sender) vapidJWT(aud string) (string, error) {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	header := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, _ := json.Marshal(map[string]any{
		"aud": aud,
		"exp": now().Add(12 * time.Hour).Unix(),
		"sub": s.Subject,
	})
	signing := header + "." + b64.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	der, err := ecdsa.SignASN1(rand.Reader, s.Keys.priv, digest[:])
	if err != nil {
		return "", err
	}
	var sig struct{ R, S *big.Int }
	if _, err := asn1.Unmarshal(der, &sig); err != nil {
		return "", err
	}
	raw := make([]byte, 64) // JWS ES256 is R||S, 32 bytes each
	sig.R.FillBytes(raw[:32])
	sig.S.FillBytes(raw[32:])
	return signing + "." + b64.EncodeToString(raw), nil
}

const recordSize = 4096

// Encrypt produces the aes128gcm body for sub (RFC 8291 §3.4), as one
// record with the 0x02 last-record delimiter.
func Encrypt(sub Subscription, payload []byte) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	as, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return encrypt(sub, payload, salt, as)
}

func encrypt(sub Subscription, payload, salt []byte, as *ecdh.PrivateKey) ([]byte, error) {
	if len(payload) > recordSize-16-1-86 {
		return nil, errors.New("webpush: payload too large")
	}
	uaRaw, err := decodeB64(sub.Keys.P256dh)
	if err != nil {
		return nil, fmt.Errorf("webpush: p256dh: %w", err)
	}
	auth, err := decodeB64(sub.Keys.Auth)
	if err != nil || len(auth) != 16 {
		return nil, errors.New("webpush: bad auth secret")
	}
	ua, err := ecdh.P256().NewPublicKey(uaRaw)
	if err != nil {
		return nil, fmt.Errorf("webpush: p256dh: %w", err)
	}
	shared, err := as.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asPub := as.PublicKey().Bytes()
	cek, nonce, err := deriveKeys(shared, auth, salt, uaRaw, asPub)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain := append(append([]byte{}, payload...), 0x02)
	ct := gcm.Seal(nil, nonce, plain, nil)

	var buf bytes.Buffer
	buf.Write(salt)
	binary.Write(&buf, binary.BigEndian, uint32(recordSize))
	buf.WriteByte(byte(len(asPub)))
	buf.Write(asPub)
	buf.Write(ct)
	return buf.Bytes(), nil
}

// deriveKeys is RFC 8291 §3.3–3.4 and RFC 8188 §2.2.
func deriveKeys(shared, auth, salt, uaPub, asPub []byte) (cek, nonce []byte, err error) {
	keyInfo := append(append([]byte("WebPush: info\x00"), uaPub...), asPub...)
	prkKey, err := hkdf.Extract(sha256.New, shared, auth)
	if err != nil {
		return nil, nil, err
	}
	ikm, err := hkdf.Expand(sha256.New, prkKey, string(keyInfo), 32)
	if err != nil {
		return nil, nil, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, nil, err
	}
	if cek, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16); err != nil {
		return nil, nil, err
	}
	nonce, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	return cek, nonce, err
}
