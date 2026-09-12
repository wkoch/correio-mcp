package imap

import (
	"encoding/base64"
	"testing"
	"unicode/utf8"
)

func FuzzDecodeText(f *testing.F) {
	f.Add([]byte("Olá"), uint16(64), false)
	f.Add([]byte{0xff, '=', '\r', '\n'}, uint16(1), true)
	f.Fuzz(func(t *testing.T, raw []byte, n uint16, truncated bool) {
		limit := int(n%4096) + 1
		for _, encoding := range []string{"8bit", "base64", "quoted-printable"} {
			out, cut, err := decodeText(raw, "utf-8", encoding, limit, truncated)
			if err == nil && (!utf8.ValidString(out) || len(out) > limit || (truncated && !cut)) {
				t.Fatal("invalid bounded text result")
			}
		}
		if utf8.Valid(raw) && len(raw) <= limit {
			out, cut, err := decodeText([]byte(base64.StdEncoding.EncodeToString(raw)), "utf-8", "base64", limit, false)
			if err != nil || cut || out != string(raw) {
				t.Fatal("valid base64 text did not round trip")
			}
		}
	})
}

func FuzzDecodeCursor(f *testing.F) {
	f.Add("INBOX", "arbitrary", uint32(1))
	f.Fuzz(func(t *testing.T, scope, token string, uid uint32) {
		if len(scope) > 256 || !utf8.ValidString(scope) {
			return
		}
		s := &Inspector{cursorKey: [32]byte{1}}
		c := readCursor{Scope: scope, Validity: 1, After: uid, High: uid}
		signed := s.encodeCursor(c)
		got, err := s.decodeCursor(signed, scope)
		if err != nil || got != c {
			t.Fatal("cursor round trip failed")
		}
		if _, err := s.decodeCursor(signed, scope+"x"); err == nil {
			t.Fatal("cross-scope cursor accepted")
		}
		other := &Inspector{cursorKey: [32]byte{2}}
		if _, err := other.decodeCursor(signed, scope); err == nil {
			t.Fatal("cross-key cursor accepted")
		}
		if got, err := s.decodeCursor(token, scope); err == nil && got.Scope != scope {
			t.Fatal("unbound cursor accepted")
		}
	})
}
