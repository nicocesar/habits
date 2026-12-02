package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// decrypt is the browser's side of RFC 8291, to check Encrypt against.
func decrypt(t *testing.T, ua *ecdh.PrivateKey, auth, body []byte) []byte {
	t.Helper()
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	if rs != recordSize {
		t.Fatalf("rs = %d", rs)
	}
	idlen := int(body[20])
	asPub := body[21 : 21+idlen]
	ct := body[21+idlen:]
	as, err := ecdh.P256().NewPublicKey(asPub)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := ua.ECDH(as)
	if err != nil {
		t.Fatal(err)
	}
	cek, nonce, err := deriveKeys(shared, auth, salt, ua.PublicKey().Bytes(), asPub)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if plain[len(plain)-1] != 0x02 {
		t.Fatalf("missing last-record delimiter")
	}
	return plain[:len(plain)-1]
}

func newSub(t *testing.T) (Subscription, *ecdh.PrivateKey, []byte) {
	ua, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	rand.Read(auth)
	var s Subscription
	s.Keys.P256dh = b64.EncodeToString(ua.PublicKey().Bytes())
	s.Keys.Auth = b64.EncodeToString(auth)
	return s, ua, auth
}

func TestEncryptRoundTrip(t *testing.T) {
	sub, ua, auth := newSub(t)
	body, err := Encrypt(sub, []byte(`{"title":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := decrypt(t, ua, auth, body); string(got) != `{"title":"hi"}` {
		t.Fatalf("got %q", got)
	}
}

// RFC 8291 Appendix A: the worked example, byte for byte.
func TestRFC8291Vector(t *testing.T) {
	asPriv, _ := decodeB64("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw")
	as, err := ecdh.P256().NewPrivateKey(asPriv)
	if err != nil {
		t.Fatal(err)
	}
	salt, _ := decodeB64("DGv6ra1nlYgDCS1FRnbzlw")
	var sub Subscription
	sub.Keys.P256dh = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	sub.Keys.Auth = "BTBZMqHH6r4Tts7J_aSIgg"
	body, err := encrypt(sub, []byte("When I grow up, I want to be a watermelon"), salt, as)
	if err != nil {
		t.Fatal(err)
	}
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if got := b64.EncodeToString(body); got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
}

func TestSend(t *testing.T) {
	priv, keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseKeys(priv); err != nil {
		t.Fatal(err)
	}
	sub, ua, auth := newSub(t)
	var gotBody []byte
	var gotAuth string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		gotAuth = r.Header.Get("Authorization")
		if r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") == "" {
			w.WriteHeader(400)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/gone") {
			w.WriteHeader(410)
			return
		}
		w.WriteHeader(201)
	}))
	defer srv.Close()
	sub.Endpoint = srv.URL + "/push/abc"
	s := &Sender{Keys: keys, Subject: "mailto:test@example.com", HTTP: srv.Client()}
	if err := s.Send(context.Background(), sub, Message{Payload: []byte("hello")}); err != nil {
		t.Fatal(err)
	}
	if string(decrypt(t, ua, auth, gotBody)) != "hello" {
		t.Fatal("payload mismatch")
	}
	// The VAPID JWT verifies with the advertised public key.
	tPart, kPart, _ := strings.Cut(strings.TrimPrefix(gotAuth, "vapid t="), ", k=")
	if kPart != keys.Public {
		t.Fatalf("k = %q", kPart)
	}
	parts := strings.Split(tPart, ".")
	sig, _ := decodeB64(parts[2])
	pubRaw, _ := decodeB64(keys.Public)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pubRaw)
	if err != nil {
		t.Fatal(err)
	}
	d := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, d[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("JWT signature does not verify")
	}
	claims, _ := decodeB64(parts[1])
	var c map[string]any
	json.Unmarshal(claims, &c)
	if c["aud"] != srv.URL || c["sub"] != "mailto:test@example.com" {
		t.Fatalf("claims %v", c)
	}

	sub.Endpoint = srv.URL + "/gone"
	if err := s.Send(context.Background(), sub, Message{Payload: []byte("x")}); err != ErrGone {
		t.Fatalf("err = %v, want ErrGone", err)
	}
}
